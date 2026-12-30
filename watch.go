package main

import (
	"context"
	"errors"
	"math/rand/v2"
	"time"
)

const (
	// pollInterval is how often the game's local API is read.
	pollInterval = 5 * time.Second

	// unresponsiveGameLimit is how long a game that is open but not answering keeps its last
	// known state before it counts as stopped.
	unresponsiveGameLimit = 30 * time.Second

	// maximumRetryWait is the longest pause between attempts to reach the alert service.
	maximumRetryWait = 60 * time.Second

	// maximumReportInterval limits how long the service can ask the companion to stay quiet.
	maximumReportInterval = 5 * time.Minute

	// maximumRetryDoublings stops the retry wait from doubling forever, which would eventually
	// overflow. By this point the wait is already past maximumRetryWait.
	maximumRetryDoublings = 6

	// goodbyeTimeout limits how long closing the app can be held up by its last message.
	goodbyeTimeout = 3 * time.Second
)

// Watcher decides what to report and when. It holds no clock or network connection of its own:
// the caller passes in the time and the readings, so tests can drive it.
//
// The caller repeats these steps:
//
//  1. Observe takes in a new reading of the game.
//  2. Due says whether a report should be sent now.
//  3. Message builds that report.
//  4. Sent or Failed records how sending it went, which decides when the next one is due.
type Watcher struct {
	// run identifies this run of the companion, so the service can tell a restart from a report
	// that arrived out of order.
	run string
	// seq is the number of the last report built. It rises by one for each attempt.
	seq int
	// gameVersion is the version of the game, or "" when it isn't known.
	gameVersion string

	// current is the latest known state of the game. It is meaningful only when known is true.
	current Reading
	// known is false until the first reading has been accepted.
	known bool
	// busySince is when the game stopped answering properly, or the zero time while it answers.
	busySince time.Time
	// lastTimeS is the game time, in seconds, of the last reading that had a world.
	lastTimeS int64
	// generation counts how many times another save has been loaded during this run.
	generation int

	// sent is what the service was last told successfully.
	sent sentState
	// nextSend is when the next report is due even if nothing changes.
	nextSend time.Time
	// failures counts the attempts that have failed since the last successful one.
	failures int
}

// sentState is the part of a report whose changes are worth sending at once.
type sentState struct {
	state      string
	generation int
	// incidents is the signature of the incidents that were sent. See Incidents.signature.
	incidents string
}

// Observe takes in one reading, or the error from trying to get one, and reports whether the
// game's state changed.
func (w *Watcher) Observe(reading Reading, readError error, now time.Time) (changed bool) {
	if readError != nil {
		if w.busySince.IsZero() {
			w.busySince = now
		}
		if now.Sub(w.busySince) < unresponsiveGameLimit {
			// A large world can keep the game busy for a moment, so keep the last known state.
			return false
		}
		// The game has been unresponsive for too long. Treat it as stopped.
		reading = Reading{State: stateStopped}
	} else {
		w.busySince = time.Time{}
	}

	if reading.World != nil {
		// Game time never runs backwards in one world, so another save was loaded.
		if reading.World.GameTimeS < w.lastTimeS {
			w.generation++
		}
		w.lastTimeS = reading.World.GameTimeS
		reading.World.Generation = w.generation
	}

	changed = !w.known || reading.State != w.current.State
	w.current = reading
	w.known = true
	return changed
}

// Due reports whether to send now: at once after a change, otherwise on schedule. After a
// failure even a change waits for the next retry.
func (w *Watcher) Due(now time.Time) bool {
	if !w.known {
		return false
	}

	scheduledTimeReached := !now.Before(w.nextSend)
	if scheduledTimeReached {
		return true
	}

	waitingToRetry := w.failures > 0
	if waitingToRetry {
		return false
	}

	if w.sent.state != w.current.State || w.sent.generation != w.generation {
		return true
	}

	// Incidents are nil when they couldn't be read, which is not news about them.
	return w.current.Incidents != nil && w.sent.incidents != w.current.Incidents.signature()
}

// Message builds the next heartbeat. Every attempt gets a new number and the latest state.
// Set closing for the last message, sent when the player closes the companion.
func (w *Watcher) Message(closing bool) Heartbeat {
	w.seq++

	state := w.current.State
	if !w.known {
		state = stateStopped
	}

	return Heartbeat{
		Run:         w.run,
		Seq:         w.seq,
		AppVersion:  version,
		GameVersion: w.gameVersion,
		State:       state,
		World:       w.current.World,
		Incidents:   w.current.Incidents,
		Closing:     closing,
	}
}

// Sent records that the service accepted a heartbeat, and schedules the next one for when the
// service asked for it.
func (w *Watcher) Sent(heartbeat Heartbeat, response HeartbeatResponse, now time.Time) {
	w.failures = 0

	// A heartbeat without a world or incidents says nothing about them, so what the service was
	// told about them earlier still stands.
	w.sent.state = heartbeat.State
	if heartbeat.World != nil {
		w.sent.generation = heartbeat.World.Generation
	}
	if heartbeat.Incidents != nil {
		w.sent.incidents = heartbeat.Incidents.signature()
	}

	requestedInterval := time.Duration(response.NextInS) * time.Second
	reportInterval := min(max(requestedInterval, pollInterval), maximumReportInterval)
	w.nextSend = now.Add(reportInterval)
}

// Failed schedules a retry. The wait doubles with each failure in a row, up to
// maximumRetryWait.
//
// random is a number from 0 to 1 that shortens the wait to between half and all of its length.
// It spreads out companions that all lost the service at the same moment, so that they don't
// all come back at the same moment too.
func (w *Watcher) Failed(now time.Time, random float64) {
	w.failures++

	doublings := min(w.failures-1, maximumRetryDoublings)
	// Shifting left by one place doubles the duration.
	fullWait := min(pollInterval<<doublings, maximumRetryWait)
	fractionOfWait := 0.5 + random/2
	w.nextSend = now.Add(time.Duration(float64(fullWait) * fractionOfWait))
}

// watch reports on the game until ctx ends, or returns errUnpaired when the service no longer
// knows this computer. It tells the player what is happening through say.
func watch(ctx context.Context, game *Game, service *Service, token string, say func(string, ...any)) error {
	watcher := &Watcher{run: newRunID()}
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()

	// offline is true while the service can't be reached, so each outage is mentioned only once.
	offline := false

	for {
		reading, readError := game.Read(ctx)

		// When ctx has ended, the reading was cut short and says nothing about the game.
		if ctx.Err() == nil {
			if watcher.Observe(reading, readError, time.Now()) {
				say("%s", describe(watcher.current))
				if watcher.current.State != stateStopped {
					watcher.gameVersion = game.Version(ctx)
				}
			}

			if watcher.Due(time.Now()) {
				heartbeat := watcher.Message(false)
				response, sendError := service.Send(ctx, token, heartbeat)
				switch {
				case sendError == nil:
					watcher.Sent(heartbeat, response, time.Now())
					if offline {
						say("Connected to the alert service again.")
					}
					offline = false
				case errors.Is(sendError, errUnpaired):
					return sendError
				case ctx.Err() == nil:
					watcher.Failed(time.Now(), rand.Float64())
					if !offline {
						say("Problem: %v. Trying again until it works.", sendError)
					}
					offline = true
				}
			}
		}

		// Wait for the next reading, or for the player to close the app.
		select {
		case <-ctx.Done():
			sayGoodbye(service, token, watcher, say)
			return nil
		case <-ticker.C:
		}
	}
}

// sayGoodbye tells the service that the companion is closing on purpose, so that its silence
// from now on doesn't raise a lost-contact alert.
func sayGoodbye(service *Service, token string, watcher *Watcher, say func(string, ...any)) {
	// The context that watch was given has already ended, so this message needs its own.
	ctx, cancel := context.WithTimeout(context.Background(), goodbyeTimeout)
	defer cancel()

	if _, err := service.Send(ctx, token, watcher.Message(true)); err != nil {
		say("Couldn't tell the service that this app is closing, so you may get a lost-contact alert.")
	}
}

// describe puts the state of the game into words for the player.
func describe(reading Reading) string {
	switch reading.State {
	case stateRunning:
		return "Watching your game at " + clean(reading.World.Site) + "."
	case statePaused:
		return "Your game is paused."
	case stateNoWorld:
		return "The game is open. Waiting for you to load a save."
	default:
		return "The game isn't running. Waiting for it to start."
	}
}
