package control

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"sync"

	"regionavd/internal/region"
)

type Lookup interface {
	Lookup(context.Context, netip.Addr) (region.Record, error)
}

type GPSReading struct {
	region.Point
	TimeUnixMillis int64 `json:"time_unix_ms"`
}

type Observation struct {
	Running          bool        `json:"running"`
	Timezone         string      `json:"timezone"`
	TimezoneProperty string      `json:"timezone_property"`
	Locale           string      `json:"locale"`
	LocaleSetting    string      `json:"locale_setting"`
	GPS              *GPSReading `json:"gps"`
	ReadErrors       []string    `json:"read_errors"`
}

type Guest interface {
	Apply(context.Context, region.Plan) (Observation, error)
	Observe(context.Context) Observation
	Snapshot(context.Context, string) error
	Stop(context.Context) error
}

type Difference struct {
	Field string `json:"field"`
	Kind  string `json:"kind"`
}

type ObservationSources struct {
	Timezone         string `json:"timezone"`
	TimezoneProperty string `json:"timezone_property"`
	Locale           string `json:"locale"`
	LocaleSetting    string `json:"locale_setting"`
	GPS              string `json:"gps"`
}

type State struct {
	Desired        *region.Plan       `json:"desired"`
	Observed       Observation        `json:"observed"`
	Sources        ObservationSources `json:"sources"`
	Consistency    string             `json:"consistency"`
	Differences    []Difference       `json:"differences"`
	LastApplyError *Failure           `json:"last_apply_error"`
}

type Failure struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (f *Failure) Error() string { return f.Message }

var ErrAccelerator = errors.New("AVD hardware acceleration unavailable")

type Service struct {
	mu        sync.Mutex
	lookup    Lookup
	catalog   *region.Catalog
	guest     Guest
	desired   *region.Plan
	lastError *Failure
}

func New(lookup Lookup, catalog *region.Catalog, guest Guest) *Service {
	return &Service{lookup: lookup, catalog: catalog, guest: guest}
}

var specialNetworks = []netip.Prefix{
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("3fff::/20"),
}

func publicIP(input string) (netip.Addr, error) {
	ip, err := netip.ParseAddr(input)
	ip = ip.Unmap()
	invalid := &Failure{Code: "invalid_exit_ip", Message: "exit_ip must be a public IPv4 or IPv6 address"}
	if err != nil || ip.Zone() != "" || !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return netip.Addr{}, invalid
	}
	for _, network := range specialNetworks {
		if network.Contains(ip) {
			return netip.Addr{}, invalid
		}
	}
	return ip, nil
}

func (s *Service) Apply(ctx context.Context, exitIP string) (State, error) {
	if !s.mu.TryLock() {
		return State{}, busy()
	}
	defer s.mu.Unlock()
	ip, err := publicIP(exitIP)
	if err != nil {
		return State{}, err
	}
	record, err := s.lookup.Lookup(ctx, ip)
	if err != nil {
		return State{}, &Failure{Code: "lookup_failed", Message: err.Error()}
	}
	if record.IP != ip {
		return State{}, &Failure{Code: "lookup_failed", Message: "lookup returned a different exit IP"}
	}
	plan, err := s.catalog.Derive(record)
	if err != nil {
		return State{}, &Failure{Code: "unsupported_region", Message: err.Error()}
	}

	// Record the attempted target before touching the guest so a partial write remains diagnosable.
	s.desired, s.lastError = &plan, nil
	observed, err := s.guest.Apply(ctx, plan)
	if err != nil {
		code := "guest_failed"
		if errors.Is(err, ErrAccelerator) {
			code = "acceleration_unavailable"
		}
		s.lastError = &Failure{Code: code, Message: err.Error()}
		return s.state(observed), s.lastError
	}
	state := s.state(observed)
	if state.Consistency != "consistent" {
		s.lastError = &Failure{
			Code: "verification_failed", Message: fmt.Sprintf("post-reboot verification is %s", state.Consistency),
		}
		state.LastApplyError = s.lastError
		return state, s.lastError
	}
	return state, nil
}

func (s *Service) State(ctx context.Context) (State, error) {
	if !s.mu.TryLock() {
		return State{}, busy()
	}
	defer s.mu.Unlock()
	return s.state(s.guest.Observe(ctx)), nil
}

func (s *Service) Reset(ctx context.Context) (State, error) {
	if !s.mu.TryLock() {
		return State{}, busy()
	}
	defer s.mu.Unlock()
	if err := s.guest.Stop(ctx); err != nil {
		return State{}, &Failure{Code: "guest_failed", Message: err.Error()}
	}
	s.desired, s.lastError = nil, nil
	return s.state(Observation{}), nil
}

func (s *Service) Snapshot(ctx context.Context, name string) error {
	if !s.mu.TryLock() {
		return busy()
	}
	defer s.mu.Unlock()
	return s.guest.Snapshot(ctx, name)
}

func (s *Service) Close(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.guest.Stop(ctx)
}

func busy() error {
	return &Failure{Code: "busy", Message: "another AVD operation is in progress"}
}

func (s *Service) state(observed Observation) State {
	state := State{
		Desired: s.desired, Observed: observed, LastApplyError: s.lastError,
		Consistency: "unconfigured", Differences: []Difference{},
		Sources: ObservationSources{
			Timezone:         "Android ZoneId.systemDefault",
			TimezoneProperty: "adb getprop persist.sys.timezone",
			Locale:           "Android Resources.Configuration localelist[0]",
			LocaleSetting:    "adb settings --user 0 get system system_locales",
			GPS:              "Android LocationManager gps provider",
		},
	}
	if state.Observed.ReadErrors == nil {
		state.Observed.ReadErrors = []string{}
	}
	if s.desired == nil {
		return state
	}
	state.Consistency = "consistent"
	check := func(field, expected, actual string) {
		switch {
		case actual == "":
			state.Differences = append(state.Differences, Difference{Field: field, Kind: "unavailable"})
		case expected != actual:
			state.Differences = append(state.Differences, Difference{Field: field, Kind: "mismatch"})
		}
	}
	check("timezone", s.desired.Timezone, observed.Timezone)
	check("timezone_property", s.desired.Timezone, observed.TimezoneProperty)
	check("locale", s.desired.Locale, observed.Locale)
	check("locale_setting", s.desired.Locale, observed.LocaleSetting)
	if observed.GPS == nil {
		state.Differences = append(state.Differences, Difference{Field: "gps", Kind: "unavailable"})
	} else if !s.desired.GPS.Matches(observed.GPS.Point) {
		state.Differences = append(state.Differences, Difference{Field: "gps", Kind: "mismatch"})
	}
	for _, difference := range state.Differences {
		if difference.Kind == "mismatch" {
			state.Consistency = "inconsistent"
			return state
		}
		state.Consistency = "unknown"
	}
	return state
}
