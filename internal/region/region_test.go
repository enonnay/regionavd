package region

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"strings"
	"testing"
)

func TestDerive(t *testing.T) {
	catalog, err := BuiltinCatalog()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		country, zone, locale, city string
		location                    Point
	}{
		{"US", "America/Los_Angeles", "en-US", "San Jose", Point{37.3393939, -121.8949553}},
		{"US", "US/Eastern", "en-US", "Miami", Point{25.7617, -80.1918}},
		{"JP", "Asia/Tokyo", "ja-JP", "Osaka", Point{34.6937, 135.5023}},
		{"DE", "Europe/Berlin", "de-DE", "Hamburg", Point{53.5511, 9.9937}},
		{"DE", "Europe/Zurich", "de-DE", "Büsingen", Point{47.6967, 8.6894}},
	} {
		t.Run(tc.zone, func(t *testing.T) {
			input := Record{
				IP: netip.MustParseAddr("8.8.8.8"), Country: tc.country, Timezone: tc.zone,
				City: tc.city, Coordinates: &tc.location, Provider: "ipwhois",
			}
			got, err := catalog.Derive(input)
			if err != nil {
				t.Fatal(err)
			}
			if got.Lookup != input || got.Timezone != tc.zone || got.Locale != tc.locale ||
				got.GPSCity != tc.city || got.GPS != tc.location || got.CoordinateData != "ipwhois" {
				t.Fatalf("wrong plan: %+v", got)
			}
		})
	}
	for _, record := range []Record{
		{Country: "US", Timezone: "Asia/Tokyo"},
		{Country: "US", Timezone: "Etc/UTC"},
		{Country: "JP", Timezone: ""},
	} {
		if _, err := catalog.Derive(record); err == nil {
			t.Errorf("accepted inconsistent or unsupported record: %+v", record)
		}
	}
}

func TestLocaleDoesNotUseGenericEnglish(t *testing.T) {
	catalog, err := ReadCatalog(strings.NewReader(
		"timezone,countries\nAsia/Tokyo,ZZ\n"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = catalog.Derive(Record{Country: "ZZ", Timezone: "Asia/Tokyo", Coordinates: &Point{35.65, 139.74}})
	if err == nil || !strings.Contains(err.Error(), "language") {
		t.Fatal("an unmapped country must not inherit a generic English locale")
	}
}

func TestLegacyCatalogOnlyValidatesRegion(t *testing.T) {
	catalog, err := ReadCatalog(strings.NewReader(
		"timezone,city,countries,latitude,longitude\nAmerica/Los_Angeles,Los Angeles,US,34.052222,-118.242778\n"))
	if err != nil {
		t.Fatal(err)
	}
	record := Record{Country: "US", Timezone: "America/Los_Angeles"}
	if _, err := catalog.Derive(record); err == nil {
		t.Fatal("missing IP coordinates must fail even with a legacy city in the catalog")
	}
	record.Coordinates = &Point{37.3393939, -121.8949553}
	plan, err := catalog.Derive(record)
	if err != nil || plan.GPS != *record.Coordinates || plan.GPSCity != "" {
		t.Fatalf("legacy catalog changed the IP coordinates or city: %+v, %v", plan, err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (roundTrip roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return roundTrip(req)
}

func TestIPWhoisReadsCoordinatesFromOneResponse(t *testing.T) {
	for _, tc := range []struct {
		city  string
		point Point
	}{
		{"San Jose", Point{37.3393939, -121.8949553}},
		{"", Point{0, -121.8949553}},
		{"", Point{37.3393939, 0}},
	} {
		provider := NewIPWhois(slog.New(slog.NewTextHandler(io.Discard, nil)))
		calls := 0
		provider.client.Transport = roundTripFunc(func(_ *http.Request) (*http.Response, error) {
			calls++
			raw := fmt.Sprintf(`{"success":true,"ip":"8.8.8.8","country_code":"US","city":%q,"latitude":%v,"longitude":%v,"timezone":{"id":"America/Los_Angeles"}}`,
				tc.city, tc.point.Latitude, tc.point.Longitude)
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(raw))}, nil
		})
		record, err := provider.Lookup(context.Background(), netip.MustParseAddr("8.8.8.8"))
		if err != nil || calls != 1 || record.Country != "US" || record.Timezone != "America/Los_Angeles" ||
			record.City != tc.city || record.Coordinates == nil || *record.Coordinates != tc.point {
			t.Fatalf("record = %+v, error = %v, calls = %d", record, err, calls)
		}
	}
}

func TestIPWhoisFailuresKeepResponse(t *testing.T) {
	const validPrefix = `{"success":true,"ip":"8.8.8.8","country_code":"US","timezone":{"id":"America/Los_Angeles"}`
	for _, test := range []struct {
		status int
		raw    string
		reason string
	}{
		{429, `{"error":{"message":"quota reached"}}`, "429"},
		{200, `{"success":true,"ip":"8.8.8.8","country_code":"US"}`, "needs the requested IP"},
		{200, `{"success":true,"ip":"1.1.1.1","country_code":"US","timezone":{"id":"America/Los_Angeles"}}`, "needs the requested IP"},
		{200, `{"success":false,"message":"Reserved range"}`, "Reserved range"},
		{200, "bad gateway HTML", "invalid IPWhois JSON"},
		{200, validPrefix + `,"longitude":-120}`, "missing latitude or longitude"},
		{200, validPrefix + `,"latitude":35,"longitude":null}`, "missing latitude or longitude"},
		{200, validPrefix + `,"latitude":91,"longitude":-120}`, "out-of-range coordinates"},
		{200, validPrefix + `,"latitude":35,"longitude":181}`, "out-of-range coordinates"},
		{200, validPrefix + `,"latitude":"35","longitude":-120}`, "invalid IPWhois JSON"},
	} {
		t.Run(fmt.Sprint(test.status, test.raw), func(t *testing.T) {
			var logs strings.Builder
			provider := NewIPWhois(slog.New(slog.NewTextHandler(&logs, nil)))
			calls := 0
			provider.client.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
				calls++
				if req.URL.String() != "https://ipwho.is/8.8.8.8" {
					t.Errorf("unexpected URL %s", req.URL)
				}
				return &http.Response{StatusCode: test.status, Body: io.NopCloser(strings.NewReader(test.raw))}, nil
			})
			_, err := provider.Lookup(context.Background(), netip.MustParseAddr("8.8.8.8"))
			if err == nil || !strings.Contains(err.Error(), test.reason) || calls != 1 {
				t.Fatalf("err = %v, calls = %d", err, calls)
			}
			log := logs.String()
			if !strings.Contains(log, "raw_response="+fmt.Sprintf("%q", test.raw)) {
				t.Fatalf("incorrect diagnostic: %s", log)
			}
		})
	}
}
