package schedule

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/jpporta/ticket-control/internal/ports"
	"github.com/jpporta/ticket-control/internal/printer"
)

// --- stubs -----------------------------------------------------------------

type stubPrinter struct{ toggles []bool }

func (p *stubPrinter) Toggle(enabled bool) { p.toggles = append(p.toggles, enabled) }
func (p *stubPrinter) PrintTask(id int32, title, description string, priority int32, createdBy string, createdAt time.Time) error {
	return nil
}
func (p *stubPrinter) PrintTasks(tasks []printer.TaskInput) error      { return nil }
func (p *stubPrinter) PrintList(list printer.ListInput) error          { return nil }
func (p *stubPrinter) PrintLink(link printer.LinkInput) error          { return nil }
func (p *stubPrinter) PrintEndOfDay(input printer.EndOfDayInput) error { return nil }
func (p *stubPrinter) PrintLetter(input printer.LetterInput) error     { return nil }
func (p *stubPrinter) PrintBip() error                                 { return nil }
func (p *stubPrinter) PrintImage(img image.Image) error               { return nil }
func (p *stubPrinter) PrintImages(imgs []image.Image) error           { return nil }

var _ ports.Printer = (*stubPrinter)(nil)

// stubRepo satisfies schedule.Repo. Only the quiet-hours read does anything.
type stubRepo struct {
	cfg    []byte
	cfgErr error
}

func (r *stubRepo) GetQuietHoursConfig(ctx context.Context) ([]byte, error) {
	return r.cfg, r.cfgErr
}
func (r *stubRepo) CreateScheduleTask(ctx context.Context, name, title, description, cronExpression, checkFunction string, createdBy int32) (int32, error) {
	return 0, nil
}
func (r *stubRepo) ToggleScheduleTask(ctx context.Context, id, createdBy int32) (ToggleScheduleRow, error) {
	return ToggleScheduleRow{}, nil
}
func (r *stubRepo) GetUserScheduleTasks(ctx context.Context, createdBy int32) ([]ScheduleRow, error) {
	return nil, nil
}
func (r *stubRepo) GetAllEnabledScheduleTasks(ctx context.Context) ([]EnabledScheduleRow, error) {
	return nil, nil
}

var _ Repo = (*stubRepo)(nil)

// --- helpers ---------------------------------------------------------------

func newTestService(repo Repo, p ports.Printer, now func() time.Time, logW io.Writer) *Service {
	s := New(repo, p, nil, nil)
	s.now = now
	s.logger = slog.New(slog.NewTextHandler(logW, nil))
	return s
}

// sp returns the UTC instant whose São Paulo (UTC-3) wall-clock time is
// hh:mm on 2026-12-17.
func sp(hh, mm int) time.Time {
	local := time.Date(2026, 12, 17, hh, mm, 0, 0, time.FixedZone("BRT", -3*3600))
	return local.UTC()
}

func cfgJSON(t *testing.T, enabled bool, start, end, zone string) []byte {
	t.Helper()
	b, err := json.Marshal(QuietHours{Enabled: enabled, Start: start, End: end, Timezone: zone})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

const spZone = "America/Sao_Paulo"

// --- window predicate ------------------------------------------------------

func TestCrossMidnightWindowBoundaries(t *testing.T) {
	qh := defaultQuietHours() // 22:00–07:00 America/Sao_Paulo
	cases := []struct {
		name string
		hh   int
		mm   int
		want bool
	}{
		{"23:59 inside", 23, 59, true},
		{"06:59 inside", 6, 59, true},
		{"22:00 inside", 22, 0, true},
		{"07:00 outside", 7, 0, false},
		{"21:59 outside", 21, 59, false},
	}
	for _, c := range cases {
		got, err := qh.WindowContains(sp(c.hh, c.mm))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got != c.want {
			t.Errorf("%s: WindowContains = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestSameDayWindow(t *testing.T) {
	qh := QuietHours{Enabled: true, Start: "08:00", End: "17:00", Timezone: spZone}
	cases := []struct {
		name string
		hh   int
		mm   int
		want bool
	}{
		{"08:00 inside", 8, 0, true},
		{"12:00 inside", 12, 0, true},
		{"16:59 inside", 16, 59, true},
		{"17:00 outside", 17, 0, false},
		{"07:59 outside", 7, 59, false},
	}
	for _, c := range cases {
		got, err := qh.WindowContains(sp(c.hh, c.mm))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got != c.want {
			t.Errorf("%s: WindowContains = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestTimezoneRespectedSPvsUTC(t *testing.T) {
	instant := time.Date(2026, 12, 17, 0, 30, 0, 0, time.UTC) // 21:30 SP, 00:30 UTC
	now := func() time.Time { return instant }

	// Same instant, São Paulo zone: 21:30 is outside 22:00–07:00.
	pSP := &stubPrinter{}
	var bufSP bytes.Buffer
	sSP := newTestService(&stubRepo{cfg: cfgJSON(t, true, "22:00", "07:00", spZone)}, pSP, now, &bufSP)
	sSP.evaluateQuietHours(context.Background())
	if len(pSP.toggles) != 0 {
		t.Errorf("SP zone: got %v toggles, want none", pSP.toggles)
	}

	// Same instant, UTC zone: 00:30 is inside 22:00–07:00.
	pUTC := &stubPrinter{}
	var bufUTC bytes.Buffer
	sUTC := newTestService(&stubRepo{cfg: cfgJSON(t, true, "22:00", "07:00", "UTC")}, pUTC, now, &bufUTC)
	sUTC.evaluateQuietHours(context.Background())
	if len(pUTC.toggles) != 1 || pUTC.toggles[0] != false {
		t.Errorf("UTC zone: got %v, want [false]", pUTC.toggles)
	}
}

// --- startup behaviour -----------------------------------------------------

func TestStartupInsideWindowDisablesPrinter(t *testing.T) {
	p := &stubPrinter{}
	var buf bytes.Buffer
	s := newTestService(&stubRepo{cfg: cfgJSON(t, true, "22:00", "07:00", spZone)}, p, func() time.Time { return sp(22, 30) }, &buf)
	s.evaluateQuietHours(context.Background())
	if len(p.toggles) != 1 || p.toggles[0] != false {
		t.Errorf("startup inside window: toggles = %v, want [false]", p.toggles)
	}
}

func TestStartupOutsideWindowDoesNothing(t *testing.T) {
	p := &stubPrinter{}
	var buf bytes.Buffer
	s := newTestService(&stubRepo{cfg: cfgJSON(t, true, "22:00", "07:00", spZone)}, p, func() time.Time { return sp(12, 0) }, &buf)
	s.evaluateQuietHours(context.Background())
	if len(p.toggles) != 0 {
		t.Errorf("startup outside window: toggles = %v, want none", p.toggles)
	}
}

func TestStartEvaluatesImmediately(t *testing.T) {
	p := &stubPrinter{}
	var buf bytes.Buffer
	s := newTestService(&stubRepo{cfg: cfgJSON(t, true, "22:00", "07:00", spZone)}, p, func() time.Time { return sp(22, 30) }, &buf)
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	if len(p.toggles) != 1 || p.toggles[0] != false {
		t.Errorf("start: toggles = %v, want [false]", p.toggles)
	}
}

// --- transitions -----------------------------------------------------------

func TestWindowStartAndEndTransitions(t *testing.T) {
	p := &stubPrinter{}
	var buf bytes.Buffer
	repo := &stubRepo{cfg: cfgJSON(t, true, "22:00", "07:00", spZone)}
	now := sp(12, 0)
	s := newTestService(repo, p, func() time.Time { return now }, &buf)

	s.evaluateQuietHours(context.Background()) // 12:00 — outside, no toggle
	if len(p.toggles) != 0 {
		t.Fatalf("evaluation 1: toggles = %v, want none", p.toggles)
	}

	now = sp(22, 1) // window start
	s.evaluateQuietHours(context.Background())
	if len(p.toggles) != 1 || p.toggles[0] != false {
		t.Fatalf("window start: toggles = %v, want [false]", p.toggles)
	}

	now = sp(22, 40) // still inside — no transition
	s.evaluateQuietHours(context.Background())
	if len(p.toggles) != 1 {
		t.Fatalf("still inside: toggles = %v, want [false]", p.toggles)
	}

	now = sp(7, 0) // window end
	s.evaluateQuietHours(context.Background())
	if len(p.toggles) != 2 || p.toggles[1] != true {
		t.Fatalf("window end: toggles = %v, want [false true]", p.toggles)
	}
}

// --- config change hot reload ---------------------------------------------

func TestConfigChangePickedUpWithoutRestart(t *testing.T) {
	p := &stubPrinter{}
	var buf bytes.Buffer
	repo := &stubRepo{cfg: cfgJSON(t, true, "22:00", "07:00", spZone)}
	now := sp(12, 0) // outside 22–07
	s := newTestService(repo, p, func() time.Time { return now }, &buf)

	s.evaluateQuietHours(context.Background())
	if len(p.toggles) != 0 {
		t.Fatalf("evaluation 1: toggles = %v, want none", p.toggles)
	}

	// Change start/end to a same-day window covering 12:00 → next tick (and
	// a manual toggle on top: the manual false is respected).
	repo.cfg = cfgJSON(t, true, "08:00", "17:00", spZone)
	s.evaluateQuietHours(context.Background())
	if len(p.toggles) != 1 || p.toggles[0] != false {
		t.Fatalf("after start/end change: toggles = %v, want [false]", p.toggles)
	}

	// Change enabled to false → window closes → re-enable.
	repo.cfg = cfgJSON(t, false, "08:00", "17:00", spZone)
	s.evaluateQuietHours(context.Background())
	if len(p.toggles) != 2 || p.toggles[1] != true {
		t.Fatalf("after enabled=false: toggles = %v, want [false true]", p.toggles)
	}

	// Change timezone: at 23:00 UTC the instant is inside a UTC 22:00–07:00
	// window (it would be outside the São Paulo one) → disable again.
	now = time.Date(2026, 12, 17, 23, 0, 0, 0, time.UTC) // 23:00 UTC inside 22–07 UTC
	repo.cfg = cfgJSON(t, true, "22:00", "07:00", "UTC")
	s.evaluateQuietHours(context.Background())
	if len(p.toggles) != 3 || p.toggles[2] != false {
		t.Fatalf("after timezone change: toggles = %v, want [false true false]", p.toggles)
	}
}

// --- invalid config ----------------------------------------------------------

func TestStartEqualsEndInactive(t *testing.T) {
	p := &stubPrinter{}
	var buf bytes.Buffer
	s := newTestService(&stubRepo{cfg: cfgJSON(t, true, "08:00", "08:00", spZone)}, p, func() time.Time { return sp(8, 30) }, &buf)
	s.evaluateQuietHours(context.Background())
	if len(p.toggles) != 0 {
		t.Errorf("toggles = %v, want none", p.toggles)
	}
	if !strings.Contains(buf.String(), "start equals end") {
		t.Errorf("expected warning about start == end, got: %s", buf.String())
	}
}

func TestInvalidJSONKeepsLastValidConfig(t *testing.T) {
	p := &stubPrinter{}
	var buf bytes.Buffer
	repo := &stubRepo{cfg: cfgJSON(t, true, "08:00", "17:00", spZone)}
	now := sp(12, 0)
	s := newTestService(repo, p, func() time.Time { return now }, &buf)

	s.evaluateQuietHours(context.Background()) // inside 08–17 → toggle(false)
	if len(p.toggles) != 1 || p.toggles[0] != false {
		t.Fatalf("evaluation 1: toggles = %v, want [false]", p.toggles)
	}

	repo.cfg = []byte(`{"enabled": tru`) // invalid JSON
	s.evaluateQuietHours(context.Background())
	if len(p.toggles) != 1 {
		t.Fatalf("after invalid JSON: toggles = %v, want still [false]", p.toggles)
	}

	// Time flows past window end; last valid config still governs.
	now = sp(18, 0)
	s.evaluateQuietHours(context.Background())
	if len(p.toggles) != 2 || p.toggles[1] != true {
		t.Fatalf("window end with last valid config: toggles = %v, want [false true]", p.toggles)
	}
}

func TestInvalidTimezoneKeepsLastValidConfig(t *testing.T) {
	p := &stubPrinter{}
	var buf bytes.Buffer
	repo := &stubRepo{cfg: cfgJSON(t, true, "08:00", "17:00", spZone)}
	now := sp(12, 0)
	s := newTestService(repo, p, func() time.Time { return now }, &buf)

	s.evaluateQuietHours(context.Background()) // inside → toggle(false)
	repo.cfg = []byte(`{"enabled": true, "start": "08:00", "end": "17:00", "timezone": "Not/AZone"}`)
	s.evaluateQuietHours(context.Background())
	if len(p.toggles) != 1 {
		t.Fatalf("after invalid timezone: toggles = %v, want still [false]", p.toggles)
	}
	if !strings.Contains(buf.String(), "invalid config") {
		t.Errorf("expected invalid-config log, got: %s", buf.String())
	}

	now = sp(18, 0)
	s.evaluateQuietHours(context.Background())
	if len(p.toggles) != 2 || p.toggles[1] != true {
		t.Fatalf("window end with last valid config: toggles = %v, want [false true]", p.toggles)
	}
}

func TestFirstReadFailureFallsBackToDefaults(t *testing.T) {
	p := &stubPrinter{}
	var buf bytes.Buffer
	s := newTestService(&stubRepo{cfg: []byte(`{`), cfgErr: errors.New("db down")}, p, func() time.Time { return sp(22, 30) }, &buf)
	s.evaluateQuietHours(context.Background()) // defaults 22–07 SP: 22:30 is inside
	if len(p.toggles) != 1 || p.toggles[0] != false {
		t.Errorf("fallback defaults: toggles = %v, want [false]", p.toggles)
	}
	if !strings.Contains(buf.String(), "defaults") {
		t.Errorf("expected fallback-to-defaults log, got: %s", buf.String())
	}
}

func TestDisabledQuietHoursNeverToggle(t *testing.T) {
	p := &stubPrinter{}
	var buf bytes.Buffer
	s := newTestService(&stubRepo{cfg: cfgJSON(t, false, "22:00", "07:00", spZone)}, p, func() time.Time { return sp(23, 0) }, &buf)
	s.evaluateQuietHours(context.Background())
	if len(p.toggles) != 0 {
		t.Errorf("disabled: toggles = %v, want none", p.toggles)
	}
}

// --- manual toggle during window -------------------------------------------

func TestManualToggleNotOverridden(t *testing.T) {
	p := &stubPrinter{}
	var buf bytes.Buffer
	repo := &stubRepo{cfg: cfgJSON(t, true, "22:00", "07:00", spZone)}
	now := sp(12, 0)
	s := newTestService(repo, p, func() time.Time { return now }, &buf)

	now = sp(23, 0) // inside window
	s.evaluateQuietHours(context.Background())
	if len(p.toggles) != 1 || p.toggles[0] != false {
		t.Fatalf("window start: toggles = %v, want [false]", p.toggles)
	}

	// Manual re-enable (PUT /toggle-printer) while still inside the window.
	p.Toggle(true)

	// Next tick: still inside → no action, manual state survives.
	now = sp(23, 5)
	s.evaluateQuietHours(context.Background())
	if len(p.toggles) != 2 {
		t.Fatalf("next tick inside window should not toggle: got %v, want [false true]", p.toggles)
	}

	// Window end still re-enables (even if it was already manually enabled).
	now = sp(7, 0)
	s.evaluateQuietHours(context.Background())
	if len(p.toggles) != 3 || p.toggles[2] != true {
		t.Fatalf("window end: toggles = %v, want [false true true]", p.toggles)
	}
}

// --- parsing ---------------------------------------------------------------

func TestParseQuietHoursDefaults(t *testing.T) {
	// Missing fields fall back sensibly: enabled defaults to true, empty
	// timezone to America/Sao_Paulo. Empty start/end is invalid.
	cfg, inactive, err := parseQuietHours([]byte(`{"enabled": true, "start": "22:00", "end": "07:00"}`))
	if err != nil || inactive {
		t.Fatalf("parse: inactive=%v err=%v", inactive, err)
	}
	loc, err := cfg.Location()
	if err != nil {
		t.Fatal(err)
	}
	if loc.String() != spZone {
		t.Errorf("default location = %v, want %v", loc, spZone)
	}

	cfg, _, err = parseQuietHours([]byte(`{"start": "08:00", "end": "17:00", "timezone": "UTC"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Enabled {
		t.Error("missing enabled should default to true")
	}

	if _, _, err := parseQuietHours([]byte(`{"enabled": true, "start": "", "end": "07:00"}`)); err == nil {
		t.Error("empty start should be invalid")
	}
	if _, _, err := parseQuietHours([]byte(`{"enabled": true, "start": "25:00", "end": "07:00"}`)); err == nil {
		t.Error("25:00 should be invalid")
	}
	if _, inactive, err := parseQuietHours([]byte(`{"start": "08:00", "end": "08:00"}`)); err != nil || !inactive {
		t.Errorf("start == end: inactive=%v err=%v, want inactive=true, err=nil", inactive, err)
	}
}
