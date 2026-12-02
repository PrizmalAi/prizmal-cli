package update

import (
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"
)

// A release the operator put off at a launch is still the answer to an
// explicit question, and the question leaves the launch's record alone. The
// store is the one query would read if it consulted the launch record: the
// file beside the config under HOME.
func TestQueryReportsASnoozedReleaseAndWritesNothing(t *testing.T) {
	setHome(t, t.TempDir())
	state := defaultState()
	if err := snooze(state, now, Outcome{Install: archInst, Latest: "v0.2.0"}); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(state.path())
	if err != nil {
		t.Fatal(err)
	}

	q := &counter{tag: "v0.2.0"}
	o := query(now, archInst, q.latest, time.Second)
	if o.Action != Warn || o.Latest != "v0.2.0" {
		t.Errorf("outcome = %+v, want Warn v0.2.0", o)
	}
	if q.calls != 1 {
		t.Errorf("queried %d times, want 1", q.calls)
	}
	after, err := os.ReadFile(state.path())
	if err != nil || string(after) != string(before) {
		t.Errorf("the record changed:\nbefore %s\nafter  %s (%v)", before, after, err)
	}
}

// The daily record does not stand in for the answer: a query asks every time.
func TestQueryAsksEvenWhenTheDailyCheckRan(t *testing.T) {
	setHome(t, t.TempDir())
	state := defaultState()
	check(now, archInst, state, (&counter{tag: "v0.1.2"}).latest)

	q := &counter{tag: "v0.2.0"}
	if o := query(now, archInst, q.latest, time.Second); o.Latest != "v0.2.0" || q.calls != 1 {
		t.Errorf("outcome = %+v after %d queries, want v0.2.0 after 1", o, q.calls)
	}
}

func TestQuerySaysNothingWithoutANewerRelease(t *testing.T) {
	setHome(t, t.TempDir())
	cases := map[string]*counter{
		"current":  {tag: "v0.1.2"},
		"older":    {tag: "v0.1.0"},
		"no tag":   {tag: "latest"},
		"failed":   {err: os.ErrDeadlineExceeded},
		"no reply": {tag: "v0.2.0"},
	}
	for name, q := range cases {
		latest := q.latest
		if name == "no reply" {
			latest = func() (string, error) { time.Sleep(time.Second); return q.latest() }
		}
		if o := query(now, archInst, latest, 50*time.Millisecond); o.Action != None {
			t.Errorf("%s: outcome = %+v, want None", name, o)
		}
	}
}

func TestQueryHonorsTheSwitchOff(t *testing.T) {
	setHome(t, t.TempDir())
	t.Setenv(OffEnv, "1")
	var hits atomic.Int32
	sw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(sw.Close)
	if o := Query(now, archInst, Switch{BaseURL: sw.URL}); o.Action != None || hits.Load() != 0 {
		t.Errorf("outcome = %+v after %d requests, want None after 0", o, hits.Load())
	}
}
