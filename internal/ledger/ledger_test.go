package ledger

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

var t0 = time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)

type book struct {
	*Ledger
	t    *testing.T
	path string
	api  *Service
	now  time.Time
}

func (b *book) must(err error) {
	b.t.Helper()
	if err != nil {
		b.t.Fatal(err)
	}
}

func open(t *testing.T) *book {
	b := &book{t: t, path: filepath.Join(t.TempDir(), "a b?#%.db"), now: t0}
	b.reopen()
	b.api = &Service{Name: "api", Target: "https://api.test", MaxGap: 3 * time.Minute, Failures: 2, Channels: []string{"slack"}, Cooldown: 10 * time.Minute}
	b.must(b.Sync(t.Context(), []*Service{b.api}))
	return b
}

// reopen is a crash and a restart.
func (b *book) reopen() {
	if b.Ledger != nil {
		b.Close()
	}
	l, err := Open(b.path)
	b.must(err)
	b.Ledger = l
	b.t.Cleanup(func() { l.Close() })
}

// checks files one check a minute: "." up, "x" down, " " none.
func (b *book) checks(script string) {
	b.t.Helper()
	for _, c := range script {
		switch c {
		case '.':
			_, err := b.Record(b.t.Context(), b.api, Check{At: b.now, Status: "up", Latency: 50 * time.Millisecond, Code: 200})
			b.must(err)
		case 'x':
			_, err := b.Record(b.t.Context(), b.api, Check{At: b.now, Status: "down", Error: "status 500"})
			b.must(err)
		}
		b.now = b.now.Add(time.Minute)
	}
}

// deliver takes every alert that is due and answers "down"/"up" with the minute.
func (b *book) deliver() (out string) {
	b.t.Helper()
	for {
		a, err := b.Claim(b.t.Context(), "slack", b.now)
		b.must(err)
		if a == nil {
			return out
		}
		out += fmt.Sprintf("%s@%.0f ", a.Kind, b.now.Sub(t0).Minutes())
		b.must(b.Settle(b.t.Context(), a.ID, b.now, nil))
	}
}

func (b *book) uptime24() string {
	b.t.Helper()
	s, err := b.Service(b.t.Context(), b.now, b.api.ID)
	b.must(err)
	if s.Uptime24h == nil {
		return "none"
	}
	return fmt.Sprint(*s.Uptime24h)
}

func (b *book) incidentList() (out string) {
	b.t.Helper()
	list, err := b.Incidents(b.t.Context(), b.now, 0, 100)
	b.must(err)
	for _, i := range list {
		end := "open"
		if i.Resolved != nil {
			end = fmt.Sprintf("%.0f %s", i.Resolved.Sub(t0).Minutes(), i.Ending)
		}
		out += fmt.Sprintf("[%.0f-%s]", i.StartedAt.Sub(t0).Minutes(), end)
	}
	return out
}

func (b *book) expect(what, got, want string) {
	b.t.Helper()
	if got != want {
		b.t.Errorf("%s: got %q, want %q", what, got, want)
	}
}

func TestUptimeIsMeasuredInTime(t *testing.T) {
	for _, c := range []struct{ name, script, want string }{
		{"no check", "", "none"},
		{"one check covers no time", ".", "none"},
		{"always up", "...........", "100"},
		{"a state lasts until the next check", ".....xx....", "80"},
		{"still down", ".....xxxxxx", "50"},
		{"unknown time counts neither way", ".....      .....", "100"},
		{"down before the gap, up after it", ".xx      ...", "75"}, // 1 up, 1 down, 2 up
		{"a missing check is no gap", ".. . .....", "100"},
	} {
		t.Run(c.name, func(t *testing.T) {
			b := open(t)
			b.checks(c.script)
			b.expect("uptime", b.uptime24(), c.want)
		})
	}
}

func TestUptimeWindow(t *testing.T) {
	b := open(t)
	b.checks("xxxxx.")
	for range 24 * 60 {
		b.checks(".")
	}
	b.expect("a day later", b.uptime24(), "100")
	s, err := b.Service(t.Context(), b.now, b.api.ID)
	b.must(err)
	if *s.Uptime7d >= 99.7 || *s.Uptime7d < 99.6 {
		t.Error("7 days:", *s.Uptime7d)
	}
	// One bad minute in a month is 99.997 %, and must not look like 100.
	b = open(t)
	b.now = b.now.Add(-time.Hour)
	b.checks("..x.")
	b.api.MaxGap = 60 * 24 * time.Hour
	b.now = t0.AddDate(0, 0, 29)
	b.checks(".")
	s, err = b.Service(t.Context(), b.now, b.api.ID)
	b.must(err)
	if *s.Uptime30d != 99.997 {
		t.Error("30 days:", *s.Uptime30d)
	}
}

func TestIncidentNeedsFailuresInARow(t *testing.T) {
	b := open(t)
	b.checks(".x.x.xx")
	b.expect("open, from the first of the two", b.incidentList(), "[5-open]")
	b.checks("xx.")
	b.expect("closed", b.incidentList(), "[5-9 recovered]")
	b.checks("x")
	b.expect("one more failure", b.incidentList(), "[5-9 recovered]")
}

func TestFailuresAroundAGapAreNotInARow(t *testing.T) {
	b := open(t)
	b.checks(".x      x")
	b.expect("incidents", b.incidentList(), "")
	b.checks("x")
	b.expect("incidents", b.incidentList(), "[8-open]")
}

func TestIncidentSurvivesARestart(t *testing.T) {
	b := open(t)
	b.checks(".x")
	b.reopen()
	b.must(b.Sync(t.Context(), []*Service{b.api}))
	b.checks("x")
	b.expect("streak continues", b.incidentList(), "[1-open]")
	b.expect("alerts", b.deliver(), "down@3 ")
	b.reopen()
	b.must(b.Sync(t.Context(), []*Service{b.api}))
	b.checks("x          x.")
	b.expect("one incident", b.incidentList(), "[1-15 recovered]")
	b.expect("alerts", b.deliver(), "up@16 ")
}

func TestAlertCooldown(t *testing.T) {
	b := open(t)
	var got string
	step := func(script string) {
		for _, c := range script {
			b.checks(string(c))
			got += b.deliver()
		}
	}
	step("xx.") // told at 2, up at 3
	step("xx.") // a second incident within ten minutes, over before they end
	step("xx")  // a third one, and it stays
	step("xxxxxxxx")
	b.expect("alerts", got, "down@2 up@3 down@12 ")
	step(".")
	b.expect("alerts", got, "down@2 up@3 down@12 up@17 ")
	b.expect("incidents", b.incidentList(), "[6-16 recovered][3-5 recovered][0-2 recovered]")
}

func TestAlertThatWasNeverTriedIsTakenBack(t *testing.T) {
	b := open(t)
	b.checks("xx.")
	b.expect("alerts", b.deliver(), "")
}

func TestAlertAfterAnUncertainAttempt(t *testing.T) {
	b := open(t)
	b.checks("xx")
	a, err := b.Claim(t.Context(), "slack", b.now)
	b.must(err)
	if a.Kind != "down" || a.Service != "api" || a.Cause != "status 500" || !a.Started.Equal(t0) || a.Attempts != 1 {
		t.Fatalf("%+v", a)
	}
	// The service recovers while the message is under way.
	b.checks(".")
	b.must(b.Settle(t.Context(), a.ID, b.now, nil))
	b.expect("alerts", b.deliver(), "up@3 ")
	b.checks("xx") // still within the cooldown of the message that did arrive
	b.expect("alerts", b.deliver(), "")
}

func TestFailedDeliveryIsRepeatedSlower(t *testing.T) {
	b := open(t)
	b.checks("xx")
	var waits []time.Duration
	last := b.now
	for end := b.now.Add(15 * time.Hour); b.now.Before(end); b.now = b.now.Add(10 * time.Second) {
		a, err := b.Claim(t.Context(), "slack", b.now)
		b.must(err)
		if a != nil {
			waits = append(waits, b.now.Sub(last))
			last = b.now
			b.must(b.Settle(t.Context(), a.ID, b.now, errors.New("status 503")))
		}
	}
	if len(waits) != 78 || waits[1] != 10*time.Second || waits[2] != 20*time.Second || waits[77] != 10*time.Minute {
		t.Errorf("%d attempts: %v", len(waits), waits)
	}
	in, err := b.Incident(t.Context(), b.now, 1)
	b.must(err)
	if len(in.Alerts) != 1 || in.Alerts[0].Error != "status 503" || in.Alerts[0].SentAt != nil || in.Alerts[0].Attempts != 78 {
		t.Errorf("%+v", in)
	}
}

// Two processes on the same file must not send an alert twice.
func TestAlertIsClaimedOnce(t *testing.T) {
	b := open(t)
	b.checks("xx")
	other, err := Open(b.path)
	b.must(err)
	defer other.Close()
	var mu sync.Mutex
	claimed := 0
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Go(func() {
			a, err := []*Ledger{b.Ledger, other}[i%2].Claim(context.Background(), "slack", b.now)
			if err != nil {
				t.Error(err)
			}
			if a != nil {
				mu.Lock()
				claimed++
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if claimed != 1 {
		t.Errorf("claimed %d times", claimed)
	}
}

func TestClockSetBack(t *testing.T) {
	b := open(t)
	b.checks(".....")
	b.now = t0.Add(-time.Hour)
	b.checks("xx")
	b.now = t0.Add(5 * time.Minute)
	b.checks(".....")
	s, err := b.Service(t.Context(), b.now, b.api.ID)
	b.must(err)
	h, err := b.History(t.Context(), b.api.ID, t0.Add(-2*time.Hour), b.now, 100)
	b.must(err)
	for i, sp := range h.Timeline {
		if sp.To.Before(sp.From) || i > 0 && sp.From.Before(h.Timeline[i-1].To) {
			t.Errorf("the timeline runs backwards: %+v", h.Timeline)
		}
	}
	if s.Uptime24h == nil || *s.Uptime24h > 100 || *s.Uptime24h < 0 {
		t.Errorf("uptime %v", s.Uptime24h)
	}
}

func TestServiceLeavesAndComesBack(t *testing.T) {
	b := open(t)
	b.checks("..xxx")
	id := b.api.ID
	other := &Service{Name: "shop", Target: "x", MaxGap: time.Minute, Failures: 1}
	b.now = b.now.Add(time.Hour)
	b.must(b.Sync(t.Context(), []*Service{other}))
	b.expect("incident", b.incidentList(), "[2-4 unmonitored]")
	b.expect("alerts", b.deliver(), "")
	list, err := b.Services(t.Context(), b.now)
	b.must(err)
	if len(list) != 1 || list[0].Name != "shop" {
		t.Errorf("%+v", list)
	}
	if _, err := b.Service(t.Context(), b.now, id); !errors.Is(err, ErrNotFound) {
		t.Error(err)
	}
	b.must(b.Sync(t.Context(), []*Service{other, b.api}))
	list, err = b.Services(t.Context(), b.now)
	b.must(err)
	if b.api.ID != id || list[1].ID != id || list[1].Uptime24h == nil {
		t.Errorf("came back as %d, was %d: %+v", b.api.ID, id, list)
	}
}

func TestOldResultIsNotTheStateNow(t *testing.T) {
	b := open(t)
	b.checks("..")
	for wait, want := range map[time.Duration]string{0: "up", time.Hour: "unknown"} {
		s, err := b.Service(t.Context(), b.now.Add(wait), b.api.ID)
		b.must(err)
		b.expect("status after "+wait.String(), s.Status, want)
	}
	o, err := b.Overview(t.Context(), b.now.Add(time.Hour))
	b.must(err)
	if o != (Overview{Services: 1, Unknown: 1}) {
		t.Errorf("%+v", o)
	}
}

func TestHistory(t *testing.T) {
	b := open(t)
	b.checks("..x.      ..")
	h, err := b.History(t.Context(), b.api.ID, t0, t0.Add(12*time.Minute), 6)
	b.must(err)
	var got string
	for _, p := range h.Points {
		avg := "-"
		if p.Avg != nil {
			avg = fmt.Sprint(*p.Avg)
		}
		got += fmt.Sprintf("%.0f:%s/%d/%d ", p.At.Sub(t0).Minutes(), avg, p.Checks, p.Failed)
	}
	b.expect("points", got, "0:50/2/0 2:50/2/1 10:50/2/0 ")
	got = ""
	for _, s := range h.Timeline {
		got += fmt.Sprintf("%s %.0f-%.0f ", s.Status, s.From.Sub(t0).Minutes(), s.To.Sub(t0).Minutes())
	}
	b.expect("timeline", got, "up 0-2 down 2-3 up 3-3 up 10-12 ")
	h, err = b.History(t.Context(), b.api.ID, t0, t0.Add(20*time.Minute), 6)
	b.must(err)
	if last := h.Timeline[3]; !last.To.Equal(t0.Add(11 * time.Minute)) {
		t.Errorf("no check for nine minutes, but the state lasts until %v", last.To)
	}
}

func TestPurge(t *testing.T) {
	b := open(t)
	b.checks("..........")
	b.must(b.Purge(t.Context(), t0.Add(5*time.Minute), t0))
	h, err := b.History(t.Context(), b.api.ID, t0, b.now, 10)
	b.must(err)
	if len(h.Points) != 5 || len(h.Timeline) != 1 || !h.Timeline[0].From.Equal(t0) {
		t.Errorf("%+v", h)
	}
}

func TestPages(t *testing.T) {
	b := open(t)
	b.checks("xx.xx.xx.xx.")
	first, err := b.Incidents(t.Context(), b.now, 0, 3)
	b.must(err)
	rest, err := b.Incidents(t.Context(), b.now, first[2].ID, 3)
	b.must(err)
	if len(first) != 3 || len(rest) != 1 || rest[0].StartedAt != t0 || first[0].Seconds != 120 {
		t.Errorf("%+v\n%+v", first, rest)
	}
}

// The chat is away while a service recovers and breaks again. What it reads
// later must end with the truth, not with "up again".
func TestMessagesAboutAServiceKeepTheirOrder(t *testing.T) {
	b := open(t)
	b.api.Cooldown = 0
	fail := func(want string) {
		t.Helper()
		a, err := b.Claim(t.Context(), "slack", b.now)
		b.must(err)
		if a == nil || a.Kind != want {
			t.Fatalf("claimed %+v, want %s", a, want)
		}
		b.must(b.Settle(t.Context(), a.ID, b.now, errors.New("unreachable")))
	}
	b.checks("xx")
	b.expect("alerts", b.deliver(), "down@2 ")
	b.checks(".")
	for range 6 {
		fail("up")
		b.checks("xxxxxx")
	}
	b.expect("nothing overtakes", b.deliver(), "up@39 down@39 ")
}

// Order and cooldown are kept per service and chat. A chat that is away holds up
// neither the other chat nor the messages about other services.
func TestServicesAndChatsDoNotWaitForEachOther(t *testing.T) {
	b := open(t)
	shop := &Service{Name: "shop", Target: "x", MaxGap: time.Hour, Failures: 1, Channels: []string{"slack", "dingtalk"}, Cooldown: time.Hour}
	b.api.Channels = shop.Channels
	b.must(b.Sync(t.Context(), []*Service{b.api, shop}))
	claim := func(channel, want string, failure error) {
		t.Helper()
		a, err := b.Claim(t.Context(), channel, b.now)
		b.must(err)
		got := "nothing"
		if a != nil {
			got = a.Service + " " + a.Kind
			b.must(b.Settle(t.Context(), a.ID, b.now, failure))
		}
		b.expect(channel, got, want)
	}
	away := errors.New("unreachable")
	b.checks("xx")
	claim("slack", "api down", nil)
	claim("dingtalk", "api down", away)
	_, err := b.Record(t.Context(), shop, Check{At: b.now, Status: "down"})
	b.must(err)
	b.checks(".")
	claim("dingtalk", "shop down", away)
	claim("dingtalk", "api up", away)
	claim("dingtalk", "nothing", nil)
	claim("slack", "shop down", nil)
	claim("slack", "api up", nil)
	claim("slack", "nothing", nil)

	// DingTalk is back. It never got a "down" about the shop, so it has no cooldown.
	for _, status := range []string{"up", "down"} {
		b.now = b.now.Add(time.Minute)
		_, err := b.Record(t.Context(), shop, Check{At: b.now, Status: status})
		b.must(err)
		if status == "up" {
			claim("slack", "shop up", nil)
			claim("dingtalk", "api up", nil)
			claim("dingtalk", "shop up", nil)
		}
	}
	claim("dingtalk", "shop down", nil)
	claim("slack", "nothing", nil)
}

// SQLite refuses a transaction that reads first and writes after another one
// has written. Every write here must take the lock at its beginning.
func TestManyWritersAtOnce(t *testing.T) {
	b := open(t)
	other, err := Open(b.path)
	b.must(err)
	defer other.Close()
	var services []*Service
	for i := range 8 {
		services = append(services, &Service{Name: fmt.Sprint(i), MaxGap: time.Hour, Failures: 1, Channels: []string{"slack"}})
	}
	b.must(b.Sync(t.Context(), services))
	var wg sync.WaitGroup
	for i, s := range services {
		wg.Go(func() {
			for n := range 40 {
				status := []string{"up", "down"}[n%2]
				if _, err := []*Ledger{b.Ledger, other}[i%2].Record(t.Context(), s, Check{At: t0.Add(time.Duration(n) * time.Second), Status: status}); err != nil {
					t.Error(err)
					return
				}
			}
		})
	}
	wg.Wait()
	list, err := b.Incidents(t.Context(), b.now, 0, 1000)
	b.must(err)
	if len(list) != 8*20 {
		t.Errorf("%d incidents, want 160", len(list))
	}
}
