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
	stateRunning = "running"
	statePaused  = "paused"
	stateNoWorld = "no_world"
	stateStopped = "stopped"
)

// World is the part of the game that is sent. It matches World in packages/protocol.
type World struct {
	GameTimeS  int64   `json:"gameTimeS"`
	Generation int     `json:"generation"`
	Site       string  `json:"site"`
	Cash       float64 `json:"cash"`
	Reputation float64 `json:"reputation"`
	Customers  int     `json:"customers"`
}

// Reading is what one look at the game found.
type Reading struct {
	State string
	World *World
	// Nil when there is no world or they couldn't be read.
	Incidents *Incidents
}

// errBusy means the game is there but didn't answer properly, which a large world can do briefly.
var errBusy = errors.New("the game didn't answer in time")

// Game reads the game's local API. It only ever sends GET requests.
type Game struct {
	base string
	http *http.Client
}

func newGame(base string) *Game {
	return &Game{base: strings.TrimRight(base, "/"), http: &http.Client{Timeout: 4 * time.Second}}
}

const maxGameResponse = 8 << 20

func (g *Game) get(ctx context.Context, path string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, g.base+path, nil)
	if err != nil {
		return nil, err
	}
	res, err := g.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, maxGameResponse))
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s answered %d", path, res.StatusCode)
	}
	return body, nil
}

func (g *Game) getJSON(ctx context.Context, path string, into any) error {
	body, err := g.get(ctx, path)
	if err != nil {
		return err
	}
	return json.Unmarshal(body, into)
}

// Read looks at the game once. A refused connection means the game isn't running; any other
// failure is errBusy.
func (g *Game) Read(ctx context.Context) (Reading, error) {
	var health struct {
		WorldReady bool `json:"world_ready"`
	}
	if err := g.getJSON(ctx, "/health", &health); err != nil {
		if isRefused(err) {
			return Reading{State: stateStopped}, nil
		}
		return Reading{}, errBusy
	}
	if !health.WorldReady {
		return Reading{State: stateNoWorld}, nil
	}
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
	// The rest is worth reporting even when this fails.
	incidents, _ := g.Incidents(ctx)
	return Reading{State: state, Incidents: incidents, World: &World{
		// Seconds, because nanoseconds stop fitting a JavaScript number at about game day 104.
		GameTimeS:  max(0, world.Meta.SimTimeNs/int64(time.Second)),
		Site:       world.Topbar.Site,
		Cash:       world.Topbar.Cash,
		Reputation: world.Topbar.Reputation,
		Customers:  max(0, world.Topbar.Customers),
	}}, nil
}

var versionLabel = regexp.MustCompile(`(?m)^uptime_build_info\{[^}]*version="([^"]{1,32})"`)

// Version returns the game's version, or "" when it can't be read.
func (g *Game) Version(ctx context.Context) string {
	body, err := g.get(ctx, "/metrics")
	if err != nil {
		return ""
	}
	if m := versionLabel.FindSubmatch(body); m != nil {
		return string(m[1])
	}
	return ""
}

// wsaConnRefused is Windows' own number for a refused connection.
const wsaConnRefused = syscall.Errno(10061)

func isRefused(err error) bool {
	return errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, wsaConnRefused)
}
