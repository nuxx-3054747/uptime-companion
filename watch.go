package main

import (
	"context"
	"errors"
	"math/rand/v2"
	"time"
)

const (
	pollEvery = 5 * time.Second
	// How long an unresponsive game keeps its last known state before it counts as stopped.
	busyLimit = 30 * time.Second
	maxWait   = 60 * time.Second
)

// Watcher decides what to report and when. It holds no clock or network of its own, so tests
// can drive it.
type Watcher struct {
	run         string
	seq         int
	gameVersion string

	current    Reading
	known      bool // false until the first reading
	busySince  time.Time
	lastTimeS  int64
	generation int

	sent     sentState
	nextSend time.Time
	failures int
}

type sentState struct {
	state      string
	generation int
	incidents  string
}

// Observe takes in one reading and reports whether the game's state changed.
func (w *Watcher) Observe(r Reading, err error, now time.Time) (changed bool) {
	if err != nil {
		if w.busySince.IsZero() {
			w.busySince = now
		}
		if w.known && now.Sub(w.busySince) < busyLimit {
			return false
		}
		if !w.known && now.Sub(w.busySince) < busyLimit {
			return false
		}
		r = Reading{State: stateStopped}
	} else {
		w.busySince = time.Time{}
	}
	if r.World != nil {
		// Game time never runs backwards in one world, so another save was loaded.
		if r.World.GameTimeS < w.lastTimeS {
			w.generation++
		}
		w.lastTimeS = r.World.GameTimeS
		r.World.Generation = w.generation
	}
	changed = !w.known || r.State != w.current.State
	w.current, w.known = r, true
	return changed
}

// Due reports whether to send now: at once after a change, otherwise on schedule. After a
// failure even a change waits for the next retry.
func (w *Watcher) Due(now time.Time) bool {
	if !w.known {
		return false
	}
	if !now.Before(w.nextSend) {
		return true
	}
	if w.failures > 0 {
		return false
	}
	if w.sent.state != w.current.State || w.sent.generation != w.generation {
		return true
	}
	return w.current.Incidents != nil && w.sent.incidents != w.current.Incidents.signature()
}

// Message builds the next heartbeat. Every attempt gets a new number and the latest state.
func (w *Watcher) Message(closing bool) Heartbeat {
	w.seq++
	state := w.current.State
	if !w.known {
		state = stateStopped
	}
	return Heartbeat{Run: w.run, Seq: w.seq, AppVersion: version, GameVersion: w.gameVersion, State: state, World: w.current.World, Incidents: w.current.Incidents, Closing: closing}
}

func (w *Watcher) Sent(beat Heartbeat, res HeartbeatResponse, now time.Time) {
	w.failures = 0
	generation := w.sent.generation
	if beat.World != nil {
		generation = beat.World.Generation
	}
	incidents := w.sent.incidents
	if beat.Incidents != nil {
		incidents = beat.Incidents.signature()
	}
	w.sent = sentState{beat.State, generation, incidents}
	next := time.Duration(res.NextInS) * time.Second
	w.nextSend = now.Add(min(max(next, pollEvery), 5*time.Minute))
}

// Failed schedules a retry. `random` is 0 to 1; it spreads out apps that lost the service together.
func (w *Watcher) Failed(now time.Time, random float64) {
	w.failures++
	wait := min(pollEvery<<min(w.failures-1, 6), maxWait)
	w.nextSend = now.Add(time.Duration(float64(wait) * (0.5 + random/2)))
}

// watch reports on the game until ctx ends, or returns errUnpaired.
func watch(ctx context.Context, game *Game, service *Service, token string, say func(string, ...any)) error {
	w := &Watcher{run: newRunID()}
	ticker := time.NewTicker(pollEvery)
	defer ticker.Stop()
	offline := false
	for {
		reading, err := game.Read(ctx)
		if ctx.Err() == nil {
			if w.Observe(reading, err, time.Now()) {
				say("%s", describe(w.current))
				if w.current.State != stateStopped {
					w.gameVersion = game.Version(ctx)
				}
			}
			if w.Due(time.Now()) {
				beat := w.Message(false)
				res, err := service.Send(ctx, token, beat)
				switch {
				case err == nil:
					w.Sent(beat, res, time.Now())
					if offline {
						say("Connected to the alert service again.")
					}
					offline = false
				case errors.Is(err, errUnpaired):
					return err
				case ctx.Err() == nil:
					w.Failed(time.Now(), rand.Float64())
					if !offline {
						say("Problem: %v. Trying again until it works.", err)
					}
					offline = true
				}
			}
		}
		select {
		case <-ctx.Done():
			// Say goodbye, so closing the app on purpose doesn't raise an alert.
			bye, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			if _, err := service.Send(bye, token, w.Message(true)); err != nil {
				say("Couldn't tell the service that this app is closing, so you may get a lost-contact alert.")
			}
			return nil
		case <-ticker.C:
		}
	}
}

func describe(r Reading) string {
	switch r.State {
	case stateRunning:
		return "Watching your game at " + clean(r.World.Site) + "."
	case statePaused:
		return "Your game is paused."
	case stateNoWorld:
		return "The game is open. Waiting for you to load a save."
	default:
		return "The game isn't running. Waiting for it to start."
	}
}
