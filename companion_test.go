package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zalando/go-keyring"
)

// The same example messages the TypeScript side checks. Unknown fields fail, so a field added
// there and missing here is noticed.
func TestExamplesMatchTheProtocol(t *testing.T) {
	for name, into := range map[string]any{
		"pair-start-request": &PairStartRequest{}, "pair-start-response": &PairStartResponse{},
		"pair-poll-paired": &PairPollResponse{}, "heartbeat-running": &Heartbeat{}, "heartbeat-stopped": &Heartbeat{},
	} {
		raw, err := os.ReadFile("testdata/protocol/" + name + ".json")
		if err != nil {
			t.Fatal(err)
		}
		d := json.NewDecoder(bytes.NewReader(raw))
		d.DisallowUnknownFields()
		if err := d.Decode(into); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		again, _ := json.Marshal(into)
		var want, got any
		json.Unmarshal(raw, &want)
		json.Unmarshal(again, &got)
		if !reflect.DeepEqual(want, got) {
			t.Errorf("%s changed:\nwant %v\ngot  %v", name, want, got)
		}
	}
}

func fakeGame(t *testing.T, ready bool, paused bool) *Game {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprintf(w, `{"world_ready":%v}`, ready) })
	mux.HandleFunc("GET /api/v1/world", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"meta":{"sim_time_ns":28600000123456789},"topbar":{"current_site_name":"Campus","cash_dollars":1.5,"reputation":1.0,"active_customer_count":12}}`)
	})
	mux.HandleFunc("GET /api/v1/snapshot", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprintf(w, `{"snapshot":{"paused":%v}}`, paused) })
	mux.HandleFunc("GET /api/v1/incidents", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"total":2,"items":[{"id":56,"root_kind":"ModuleFailed","band":"annoying","started_at_ns":6148800000000001,"resolved_at_ns":0,"root_message":"died","affected_customer_ids":[1,2],"revenue_at_risk_per_hour_dollars":1.5},
			{"id":55,"root_kind":"HostFailed","band":"serious","started_at_ns":1,"resolved_at_ns":2,"affected_customer_ids":[]}]}`)
	})
	mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, "# HELP x\nuptime_build_info{site=\"a\",version=\"0.2.1\"} 1\n")
	})
	s := httptest.NewServer(mux)
	t.Cleanup(s.Close)
	return newGame(s.URL)
}

func TestReadGame(t *testing.T) {
	ctx := context.Background()
	r, err := fakeGame(t, true, false).Read(ctx)
	if err != nil || r.State != stateRunning || *r.World != (World{28600000, 0, "Campus", 1.5, 1, 12}) {
		t.Fatalf("running: %+v %+v %v", r, r.World, err)
	}
	if want := (&Incidents{true, []Incident{{56, "ModuleFailed", "annoying", 6148800, "died", 2, 1.5}}}); !reflect.DeepEqual(r.Incidents, want) {
		t.Errorf("incidents %+v", r.Incidents)
	}
	if r, _ := fakeGame(t, true, true).Read(ctx); r.State != statePaused {
		t.Errorf("paused: %+v", r)
	}
	if r, _ := fakeGame(t, false, false).Read(ctx); r.State != stateNoWorld || r.World != nil {
		t.Errorf("no world: %+v", r)
	}
	if v := fakeGame(t, true, false).Version(ctx); v != "0.2.1" {
		t.Errorf("version %q", v)
	}
	closed := httptest.NewServer(nil)
	closed.Close()
	if r, err := newGame(closed.URL).Read(ctx); err != nil || r.State != stateStopped {
		t.Errorf("not running: %+v %v", r, err)
	}
	broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) }))
	defer broken.Close()
	if _, err := newGame(broken.URL).Read(ctx); !errors.Is(err, errBusy) {
		t.Errorf("broken: %v", err)
	}
}

func at(s int) time.Time { return time.Unix(int64(1_000_000+s), 0) }
func running(gameTimeS int64) Reading {
	return Reading{State: stateRunning, World: &World{GameTimeS: gameTimeS}}
}

func TestSendsOnScheduleAndAtOnceOnChange(t *testing.T) {
	w := &Watcher{}
	if w.Due(at(0)) {
		t.Error("due before the first reading")
	}
	w.Observe(running(100), nil, at(0))
	if !w.Due(at(0)) {
		t.Error("the first reading should be sent")
	}
	w.Sent(w.Message(false), HeartbeatResponse{30}, at(0))
	w.Observe(running(400), nil, at(5))
	if w.Due(at(5)) || !w.Due(at(30)) {
		t.Error("unchanged state should wait 30 seconds")
	}
	w.Observe(Reading{State: stateStopped}, nil, at(10))
	if !w.Due(at(10)) {
		t.Error("a change should be sent at once")
	}
	w.Failed(at(10), 1)
	if w.Due(at(14)) || !w.Due(at(15)) {
		t.Error("after a failure, wait for the retry")
	}
}

func TestOlderSaveRaisesGenerationOnce(t *testing.T) {
	w := &Watcher{}
	for i, step := range []struct{ time, generation int64 }{{1000, 0}, {1300, 0}, {200, 1}, {500, 1}, {500, 1}} {
		w.Observe(running(step.time), nil, at(i*5))
		if got := w.Message(false).World.Generation; int64(got) != step.generation {
			t.Errorf("step %d: generation %d", i, got)
		}
	}
	// The game was closed and an older save loaded after it.
	w.Observe(Reading{State: stateStopped}, nil, at(30))
	w.Observe(running(499), nil, at(35))
	if w.generation != 2 {
		t.Errorf("generation %d after a restart", w.generation)
	}
}

func TestIncidentNewsIsSentAtOnce(t *testing.T) {
	w := &Watcher{}
	see := func(s int, i *Incidents) bool {
		r := running(int64(s))
		r.Incidents = i
		w.Observe(r, nil, at(s))
		due := w.Due(at(s))
		if due {
			w.Sent(w.Message(false), HeartbeatResponse{600}, at(s))
		}
		return due
	}
	one := func(band string, customers int) *Incidents {
		return &Incidents{true, []Incident{{ID: 1, Band: band, Customers: customers}}}
	}
	for i, step := range []struct {
		incidents *Incidents
		due       bool
	}{
		{&Incidents{Complete: true}, true}, // the first report
		{&Incidents{Complete: true}, false},
		{one("annoying", 1), true},
		{one("annoying", 9), false},
		{nil, false}, // couldn't be read: no news
		{one("annoying", 9), false},
		{one("serious", 9), true},
		{&Incidents{Complete: true}, true},
	} {
		if got := see(i*5, step.incidents); got != step.due {
			t.Errorf("step %d: due %v", i, got)
		}
	}
}

func TestStoppedGameSettlesDown(t *testing.T) {
	w := &Watcher{}
	w.Observe(running(1000), nil, at(0))
	w.Observe(running(10), nil, at(5))
	w.Sent(w.Message(false), HeartbeatResponse{30}, at(5))
	w.Observe(Reading{State: stateStopped}, nil, at(10))
	w.Sent(w.Message(false), HeartbeatResponse{30}, at(10))
	if w.Due(at(15)) {
		t.Error("a stopped game shouldn't be sent on every poll")
	}
}

func TestBusyGameKeepsItsStateForAWhile(t *testing.T) {
	w := &Watcher{}
	w.Observe(running(100), nil, at(0))
	w.Observe(Reading{}, errBusy, at(5))
	w.Observe(Reading{}, errBusy, at(34))
	if w.current.State != stateRunning {
		t.Error("a short hang shouldn't look like a stopped game")
	}
	w.Observe(Reading{}, errBusy, at(35))
	if w.current.State != stateStopped {
		t.Error("30 seconds without an answer should count as stopped")
	}
}

func TestRetryWaitsGrowToAMinute(t *testing.T) {
	w := &Watcher{}
	for i, want := range []int{5, 10, 20, 40, 60, 60, 60, 60, 60, 60} {
		w.Failed(at(0), 1)
		if got := w.nextSend.Sub(at(0)); got != time.Duration(want)*time.Second {
			t.Errorf("failure %d waits %v", i+1, got)
		}
	}
}

func TestServiceAddress(t *testing.T) {
	for address, ok := range map[string]bool{
		"https://alerts.example": true, "http://localhost:3001": true, "http://127.0.0.1:3001/": true, "http://[::1]:1": true,
		"http://alerts.example": false, "http://localhost.evil.example": false, "alerts.example": false, "ftp://localhost": false, "": false,
	} {
		if _, err := newService(address); (err == nil) != ok {
			t.Errorf("%q: %v", address, err)
		}
	}
}

func TestOnlyTheServiceCanUnpair(t *testing.T) {
	answer := `{"error":"Not paired"}`
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(401); fmt.Fprint(w, answer) }))
	defer s.Close()
	service, _ := newService(s.URL)
	if _, err := service.Send(context.Background(), "t", Heartbeat{}); !errors.Is(err, errUnpaired) {
		t.Errorf("got %v", err)
	}
	answer = "<html>Sign in to the hotel wifi</html>"
	if _, err := service.Send(context.Background(), "t", Heartbeat{}); err == nil || errors.Is(err, errUnpaired) {
		t.Errorf("got %v", err)
	}
}

func TestTokenIsNotSentToARedirect(t *testing.T) {
	reached := false
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true }))
	defer other.Close()
	s := httptest.NewServer(http.RedirectHandler(other.URL, http.StatusTemporaryRedirect))
	defer s.Close()
	service, _ := newService(s.URL)
	if _, err := service.Send(context.Background(), "secret", Heartbeat{}); err == nil || reached {
		t.Errorf("err %v, reached %v", err, reached)
	}
}

func TestTokenStore(t *testing.T) {
	check := func(t *testing.T, inFile bool) {
		s := &TokenStore{"https://alerts.example", t.TempDir()}
		if token, err := s.Load(); token != "" || err != nil {
			t.Fatalf("empty store: %q %v", token, err)
		}
		if err := s.Save("abc"); err != nil {
			t.Fatal(err)
		}
		if token, _ := s.Load(); token != "abc" {
			t.Errorf("loaded %q", token)
		}
		info, err := os.Stat(s.file())
		if inFile != (err == nil) {
			t.Errorf("file exists: %v", err == nil)
		}
		// Windows has no mode bits: the file is kept private by the profile folder it is in.
		if inFile && runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
			t.Errorf("file mode %v", info.Mode())
		}
		s.Clear()
		if token, _ := s.Load(); token != "" {
			t.Errorf("still %q after clearing", token)
		}
	}
	t.Run("keychain", func(t *testing.T) { keyring.MockInit(); check(t, false) })
	t.Run("file", func(t *testing.T) { keyring.MockInitWithError(errors.New("no keychain")); check(t, true) })
}

func TestWatchReportsThenSaysGoodbye(t *testing.T) {
	var mu sync.Mutex
	var beats []Heartbeat
	ctx, cancel := context.WithCancel(context.Background())
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b Heartbeat
		json.NewDecoder(r.Body).Decode(&b)
		mu.Lock()
		beats = append(beats, b)
		mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("authorization %q", r.Header.Get("Authorization"))
		}
		fmt.Fprint(w, `{"nextInS":30}`)
		cancel()
	}))
	defer s.Close()
	service, _ := newService(s.URL)
	var said []string
	if err := watch(ctx, fakeGame(t, true, false), service, "tok", func(f string, a ...any) { said = append(said, fmt.Sprintf(f, a...)) }); err != nil {
		t.Fatal(err)
	}
	last := beats[len(beats)-1]
	if beats[0].State != stateRunning || beats[0].GameVersion != "0.2.1" || beats[0].Closing || !last.Closing || last.Seq <= beats[0].Seq {
		t.Errorf("beats %+v", beats)
	}
	if !strings.Contains(strings.Join(said, "\n"), "Watching your game at Campus") {
		t.Errorf("said %q", said)
	}
}
