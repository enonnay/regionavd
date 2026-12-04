package control

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"regionavd/internal/region"
)

type fixture struct {
	calls  int
	writes []region.Plan
	state  Observation
	err    error
}

func (f *fixture) Lookup(_ context.Context, ip netip.Addr) (region.Record, error) {
	f.calls++
	switch ip.String() {
	case "8.8.8.8":
		return region.Record{
			IP: ip, Timezone: "America/Los_Angeles", Country: "US", Provider: "fixture", City: "San Jose",
			Coordinates: &region.Point{Latitude: 37.3393939, Longitude: -121.8949553},
		}, nil
	case "8.8.4.4":
		return region.Record{
			IP: ip, Timezone: "America/Los_Angeles", Country: "US", Provider: "fixture", City: "San Francisco",
			Coordinates: &region.Point{Latitude: 37.7749, Longitude: -122.4194},
		}, nil
	case "9.9.9.9":
		return region.Record{
			IP: ip, Timezone: "Asia/Tokyo", Country: "JP", Provider: "fixture", City: "Osaka",
			Coordinates: &region.Point{Latitude: 34.6937, Longitude: 135.5023},
		}, nil
	case "4.2.2.2":
		return region.Record{IP: ip, Timezone: "America/Los_Angeles", Country: "US", Provider: "fixture"}, nil
	default:
		return region.Record{}, errors.New("lookup timeout")
	}
}

func (f *fixture) Apply(_ context.Context, p region.Plan) (Observation, error) {
	f.writes = append(f.writes, p)
	f.state = Observation{
		Running: true, Timezone: p.Timezone, TimezoneProperty: p.Timezone,
		Locale: p.Locale, LocaleSetting: p.Locale, GPS: &GPSReading{Point: p.GPS, TimeUnixMillis: 100},
	}
	return f.state, f.err
}

func (f *fixture) Observe(context.Context) Observation    { return f.state }
func (f *fixture) Snapshot(context.Context, string) error { return nil }
func (f *fixture) Stop(context.Context) error             { f.state = Observation{}; return nil }

func newFixture(t *testing.T) (*fixture, *Service) {
	t.Helper()
	catalog, err := region.BuiltinCatalog()
	if err != nil {
		t.Fatal(err)
	}
	f := new(fixture)
	return f, New(f, catalog, f)
}

func TestApplyChangeAndDrift(t *testing.T) {
	f, service := newFixture(t)
	ctx := context.Background()
	for i, ip := range []string{"8.8.8.8", "8.8.4.4", "9.9.9.9"} {
		state, err := service.Apply(ctx, ip)
		if err != nil || f.calls != i+1 || len(f.writes) != i+1 || state.Consistency != "consistent" {
			t.Fatalf("state=%+v error=%v lookups=%d writes=%d", state, err, f.calls, len(f.writes))
		}
	}
	first, second := f.writes[0], f.writes[1]
	if first.Timezone != second.Timezone || first.Locale != second.Locale ||
		first.GPS != (region.Point{Latitude: 37.3393939, Longitude: -121.8949553}) ||
		second.GPS != (region.Point{Latitude: 37.7749, Longitude: -122.4194}) {
		t.Fatalf("same-timezone exits must keep their own GPS coordinates: %+v, %+v", first, second)
	}
	if f.state.Locale != "ja-JP" || f.state.Timezone != "Asia/Tokyo" || f.state.GPS.Point != (region.Point{Latitude: 34.6937, Longitude: 135.5023}) {
		t.Fatalf("wrong observed fixture: %+v", f.state)
	}
	f.state.Locale = "en-US"
	f.state.GPS = nil
	state, err := service.State(ctx)
	if err != nil || state.Consistency != "inconsistent" || len(state.Differences) != 2 ||
		state.Differences[0] != (Difference{Field: "locale", Kind: "mismatch"}) ||
		state.Differences[1] != (Difference{Field: "gps", Kind: "unavailable"}) {
		t.Fatalf("did not report drift: %+v, %v", state, err)
	}
	state, err = service.Reset(ctx)
	if err != nil || state.Consistency != "unconfigured" || state.Observed.Running || state.Desired != nil {
		t.Fatalf("reset: %+v, %v", state, err)
	}
}

func TestFailedLookupNeverWrites(t *testing.T) {
	f, service := newFixture(t)
	ctx := context.Background()
	for _, ip := range []string{"1.1.1.1", "127.0.0.1", "100.64.0.1", "2001:db8::1"} {
		if _, err := service.Apply(ctx, ip); err == nil {
			t.Errorf("accepted %s", ip)
		}
	}
	if f.calls != 1 || len(f.writes) != 0 {
		t.Fatalf("lookups=%d guest writes=%d", f.calls, len(f.writes))
	}
}

func TestMissingCoordinatesNeverWritesOrReplacesExistingTarget(t *testing.T) {
	f, service := newFixture(t)
	ctx := context.Background()
	if _, err := service.Apply(ctx, "8.8.8.8"); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Apply(ctx, "4.2.2.2"); err == nil || !strings.Contains(err.Error(), "no valid coordinates") {
		t.Fatalf("missing coordinates: %v", err)
	}
	current, err := service.State(ctx)
	if err != nil || len(f.writes) != 1 || current.Desired == nil ||
		current.Desired.Lookup.IP.String() != "8.8.8.8" || current.Consistency != "consistent" {
		t.Fatalf("existing guest target changed: %+v, %v", current, err)
	}
}

func TestHTTP(t *testing.T) {
	f, service := newFixture(t)
	handler := Handler(service)
	send := func(method, path, body string, origin bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://127.0.0.1:8840"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if origin {
			r.Header.Set("Origin", "https://example.com")
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	if response := send(http.MethodPost, "/reset", "", true); response.Code != 403 {
		t.Fatalf("cross-origin reset got %d", response.Code)
	}
	if response := send(http.MethodPost, "/apply", `{"exit_ip":"8.8.8.8"}{}`, false); response.Code != 400 || f.calls != 0 {
		t.Fatalf("invalid request got %d, calls=%d", response.Code, f.calls)
	}
	f.err = ErrAccelerator
	result := send(http.MethodPost, "/apply", `{"exit_ip":"8.8.8.8"}`, false)
	var body errorResponse
	if err := json.Unmarshal(result.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if result.Code != 503 || body.Error.Code != "acceleration_unavailable" || body.State.Desired == nil {
		t.Fatalf("accelerator error: %d %s", result.Code, result.Body.String())
	}
	if response := send(http.MethodGet, "/state", "", false); response.Code != 200 {
		t.Fatalf("state got %d", response.Code)
	}
}
