package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"syscall"
	"time"
)

// States the service knows. They match GameState in packages/protocol.
const (
	// stateRunning means a save is loaded and game time is passing.
	stateRunning = "running"
	// statePaused means a save is loaded and the game is paused.
	statePaused = "paused"
	// stateNoWorld means the game is open, but no save is loaded.
	stateNoWorld = "no_world"
	// stateStopped means the game isn't open.
	stateStopped = "stopped"
)

const (
	// gameRequestTimeout is how long the game has to answer one request.
	gameRequestTimeout = 4 * time.Second

	// maxGameResponseBytes is the most that is read of one answer from the game: 8 MiB.
	maxGameResponseBytes = 8 * 1024 * 1024
)

// World is the part of the game that is sent. It matches World in packages/protocol.
type World struct {
	// GameTimeS is how much time has passed inside the game, in seconds.
	GameTimeS int64 `json:"gameTimeS"`
	// Generation counts the saves loaded during this run of the companion. The Watcher sets it.
	Generation int `json:"generation"`
	// Site is the name of the site the player is looking at.
	Site string `json:"site"`
	// Cash is the player's money, in dollars.
	Cash       float64 `json:"cash"`
	Reputation float64 `json:"reputation"`
	// Customers is the number of active customers.
	Customers int `json:"customers"`
}

// Reading is what one look at the game found.
type Reading struct {
	// State is one of the state constants above.
	State string
	// World is nil when no save is loaded.
	World *World
	// Incidents is nil when there is no world or they couldn't be read.
	Incidents *Incidents
}

// errBusy means the game is there but didn't answer properly, which a large world can do briefly.
var errBusy = errors.New("the game didn't answer in time")

// Game reads the game's local API. It only ever sends GET requests.
type Game struct {
	base string // the address of the API, without a slash at the end
	http *http.Client
}

func newGame(base string) *Game {
	return &Game{
		base: strings.TrimRight(base, "/"),
		http: &http.Client{Timeout: gameRequestTimeout},
	}
}

// get returns the body of the game's answer. Any status other than 200 is an error.
func (g *Game) get(ctx context.Context, path string) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, g.base+path, nil)
	if err != nil {
		return nil, err
	}

	response, err := g.http.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()

	body, err := io.ReadAll(io.LimitReader(response.Body, maxGameResponseBytes))
	if err != nil {
		return nil, err
	}
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s answered %d", path, response.StatusCode)
	}
	return body, nil
}

// getJSON decodes the game's answer into the value that destination points to.
func (g *Game) getJSON(ctx context.Context, path string, destination any) error {
	body, err := g.get(ctx, path)
	if err != nil {
		return err
	}
	return json.Unmarshal(body, destination)
}

// Read looks at the game once. A refused connection means the game isn't running; any other
// failure is errBusy.
func (g *Game) Read(ctx context.Context) (Reading, error) {
	// First, is the game open, and is a save loaded?
	var health struct {
		WorldReady bool `json:"world_ready"`
	}
	if err := g.getJSON(ctx, "/health", &health); err != nil {
		if isConnectionRefused(err) {
			return Reading{State: stateStopped}, nil
		}
		return Reading{}, errBusy
	}
	if !health.WorldReady {
		return Reading{State: stateNoWorld}, nil
	}

	// A save is loaded, so read the figures for it.
	var world struct {
		Meta struct {
			SimTimeNs int64 `json:"sim_time_ns"`
		} `json:"meta"`
		Topbar struct {
			Site       string  `json:"current_site_name"`
			Cash       float64 `json:"cash_dollars"`
			Reputation float64 `json:"reputation"`
			Customers  int     `json:"active_customer_count"`
		} `json:"topbar"`
	}
	if err := g.getJSON(ctx, "/api/v1/world", &world); err != nil {
		return Reading{}, errBusy
	}

	// Whether the game is paused is only in the snapshot, so ask for just that section of it.
	var pause struct {
		Snapshot struct {
			Paused bool `json:"paused"`
		} `json:"snapshot"`
	}
	if err := g.getJSON(ctx, "/api/v1/snapshot?sections=paused", &pause); err != nil {
		return Reading{}, errBusy
	}
	state := stateRunning
	if pause.Snapshot.Paused {
		state = statePaused
	}

	// The error is ignored on purpose: the rest is worth reporting even when this fails.
	incidents, _ := g.Incidents(ctx)

	return Reading{
		State:     state,
		Incidents: incidents,
		World: &World{
			// Seconds, because nanoseconds stop fitting a JavaScript number at about game day 104.
			GameTimeS:  max(0, world.Meta.SimTimeNs/int64(time.Second)),
			Site:       world.Topbar.Site,
			Cash:       world.Topbar.Cash,
			Reputation: world.Topbar.Reputation,
			Customers:  max(0, world.Topbar.Customers),
		},
	}, nil
}

// gameVersionPattern finds the game's version in its Prometheus metrics, in a line such as
//
//	uptime_build_info{site="a",version="0.2.1"} 1
var gameVersionPattern = regexp.MustCompile(`(?m)^uptime_build_info\{[^}]*version="([^"]{1,32})"`)

// Version returns the game's version, or "" when it can't be read.
func (g *Game) Version(ctx context.Context) string {
	metrics, err := g.get(ctx, "/metrics")
	if err != nil {
		return ""
	}

	match := gameVersionPattern.FindSubmatch(metrics)
	if match == nil {
		return ""
	}
	// match[0] is the whole line. match[1] is the part in parentheses: the version itself.
	return string(match[1])
}

// windowsConnectionRefused is Windows' own number for a refused connection (WSAECONNREFUSED).
const windowsConnectionRefused = syscall.Errno(10061)

// isConnectionRefused reports whether nothing was listening at the address.
func isConnectionRefused(err error) bool {
	return errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, windowsConnectionRefused)
}
