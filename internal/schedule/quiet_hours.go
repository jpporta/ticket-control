package schedule

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
	_ "time/tzdata" // embed IANA zones so LoadLocation works on alpine without system zoneinfo
)

const (
	// DB read timeout for each quiet-hours evaluation tick.
	quietHoursReadTimeout = 3 * time.Second

	defaultQuietHoursStart = "22:00"
	defaultQuietHoursEnd   = "07:00"
	defaultQuietHoursZone  = "America/Sao_Paulo"
)

// QuietHours is the parsed `quiet-hours` config row. The window may cross
// midnight (e.g. 22:00–07:00 means "disabled from 22:00 until 07:00 next
// day"). Start and end are "HH:MM" 24-hour times in the configured zone.
type QuietHours struct {
	Enabled  bool   `json:"enabled"`
	Start    string `json:"start"`
	End      string `json:"end"`
	Timezone string `json:"timezone"`
}

// UnmarshalJSON defaults Enabled to true when the field is absent, so a
// partial config row behaves like the seeded defaults instead of silently
// disabling quiet hours.
func (q *QuietHours) UnmarshalJSON(b []byte) error {
	type alias QuietHours
	aux := alias{Enabled: true}
	if err := json.Unmarshal(b, &aux); err != nil {
		return err
	}
	*q = QuietHours(aux)
	return nil
}

// Location returns the IANA location for the configured timezone, or
// America/Sao_Paulo when the field is empty.
func (q QuietHours) Location() (*time.Location, error) {
	zone := q.Timezone
	if zone == "" {
		zone = defaultQuietHoursZone
	}
	return time.LoadLocation(zone)
}

// WindowContains reports whether t (converted to the configured location) is
// inside [start, end). A window where start precedes end is same-day; a
// window where end precedes start wraps midnight. start == end never
// matches and is rejected by the caller.
func (q QuietHours) WindowContains(t time.Time) (bool, error) {
	loc, err := q.Location()
	if err != nil {
		return false, err
	}
	local := t.In(loc)
	nowMin := local.Hour()*60 + local.Minute()
	startMin, err := parseHHMM(q.Start)
	if err != nil {
		return false, err
	}
	endMin, err := parseHHMM(q.End)
	if err != nil {
		return false, err
	}
	if startMin < endMin {
		return nowMin >= startMin && nowMin < endMin, nil
	}
	return nowMin >= startMin || nowMin < endMin, nil
}

func parseHHMM(s string) (int, error) {
	t, err := time.Parse("15:04", s)
	if err != nil {
		return 0, err
	}
	return t.Hour()*60 + t.Minute(), nil
}

// evaluateQuietHours reads the `quiet-hours` config row, recomputes the
// in-window state and acts only on transitions: entering the window disables
// the printer, leaving it re-enables the printer (always — even if the
// printer was manually disabled earlier in the day). Invalid config keeps the
// last valid one; on first failure the defaults (22:00–07:00,
// America/Sao_Paulo, enabled) apply. Never panics and never returns an
// error: all failures are logged.
func (s *Service) evaluateQuietHours(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, quietHoursReadTimeout)
	defer cancel()

	raw, err := s.repo.GetQuietHoursConfig(ctx)
	if err != nil {
		if !s.qhValid {
			// First read failed: fall back to defaults (which are themselves
			// well-formed, so they act as the config from here on).
			s.logger.Error("quiet hours: config read failed, using defaults", "err", err)
			s.applyQuietHours(defaultQuietHours(), true)
		} else {
			s.logger.Error("quiet hours: config read failed, keeping last valid config", "err", err)
		}
	} else {
		cfg, inactive, err := parseQuietHours(raw)
		switch {
		case err != nil:
			if !s.qhValid {
				s.logger.Error("quiet hours: invalid config, using defaults", "err", err)
				s.applyQuietHours(defaultQuietHours(), true)
			} else {
				s.logger.Error("quiet hours: invalid config, keeping last valid config", "err", err)
			}
		case inactive:
			s.logger.Warn("quiet hours: start equals end, treating as inactive")
			s.applyQuietHours(cfg, false)
		default:
			if !s.qhValid {
				s.logger.Info("quiet hours: config loaded", "enabled", cfg.Enabled, "start", cfg.Start, "end", cfg.End, "timezone", cfg.Timezone)
			}
			s.applyQuietHours(cfg, true)
		}
	}

	t := s.now()
	inWindow := s.inWindow(t)

	if inWindow && !s.qhPrevWindow {
		s.logger.Info("quiet hours: window started, disabling printer")
		s.printer.Toggle(false)
	}
	if !inWindow && s.qhPrevWindow {
		s.logger.Info("quiet hours: window ended, re-enabling printer")
		s.printer.Toggle(true)
	}
	s.qhPrevWindow = inWindow
}

// applyQuietHours swaps in a config, marking it valid unless inactive (a
// start == end window is applied but can never fire).
func (s *Service) applyQuietHours(cfg QuietHours, valid bool) {
	s.qhCfg = cfg
	s.qhValid = valid
}

// inWindow evaluates the current config at the given time. Disabled (or
// inactive) configs never match; location or time parsing problems keep the
// previous config active by contract, so here they just mean "outside".
func (s *Service) inWindow(t time.Time) bool {
	if !s.qhCfg.Enabled {
		return false
	}
	if !s.qhValid {
		return false
	}
	in, err := s.qhCfg.WindowContains(t)
	if err != nil {
		return false
	}
	return in
}

// parseQuietHours validates the JSON config. inactive=true means start ==
// end: the config is applied but the window never matches and the caller
// should log a warning.
func parseQuietHours(raw []byte) (cfg QuietHours, inactive bool, err error) {
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return QuietHours{}, false, err
	}
	if cfg.Start == "" || cfg.End == "" {
		return QuietHours{}, false, fmt.Errorf("start/end must be set")
	}
	if cfg.Start == cfg.End {
		return cfg, true, nil
	}
	if _, err := parseHHMM(cfg.Start); err != nil {
		return QuietHours{}, false, err
	}
	if _, err := parseHHMM(cfg.End); err != nil {
		return QuietHours{}, false, err
	}
	if _, err := cfg.Location(); err != nil {
		return QuietHours{}, false, err
	}
	return cfg, false, nil
}

func defaultQuietHours() QuietHours {
	return QuietHours{Enabled: true, Start: defaultQuietHoursStart, End: defaultQuietHoursEnd, Timezone: defaultQuietHoursZone}
}
