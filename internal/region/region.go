package region

import (
	_ "embed"
	"encoding/csv"
	"fmt"
	"io"
	"math"
	"net/netip"
	"regexp"
	"strings"
	"time"
	_ "time/tzdata"

	"golang.org/x/text/language"
)

//go:embed timezone-regions.csv
var defaultRegions string

type Point struct {
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
}

func (p Point) Valid() bool {
	return math.Abs(p.Latitude) <= 90 && math.Abs(p.Longitude) <= 180
}

// Matches allows for Android and the emulator rounding GPS fixes.
func (p Point) Matches(other Point) bool {
	return math.Abs(p.Latitude-other.Latitude) <= 0.0002 &&
		math.Abs(p.Longitude-other.Longitude) <= 0.0002
}

type Record struct {
	IP          netip.Addr `json:"exit_ip"`
	Country     string     `json:"country"`
	Timezone    string     `json:"timezone"`
	Provider    string     `json:"provider"`
	City        string     `json:"-"`
	Coordinates *Point     `json:"-"`
}

type Plan struct {
	Lookup         Record `json:"lookup"`
	Timezone       string `json:"timezone"`
	Locale         string `json:"locale"`
	GPS            Point  `json:"gps"`
	GPSCity        string `json:"gps_city"`
	CoordinateData string `json:"coordinate_data"`
}

type Catalog struct {
	countriesByZone map[string]string
}

var countryCode = regexp.MustCompile(`^[A-Z]{2}$`)
var zoneName = regexp.MustCompile(`^[A-Za-z][A-Za-z_0-9+./-]*$`)

// x/text can return English for an unmapped region. Accept it only where v1
// explicitly supports an English locale.
const englishRegions = "|AG|AI|AU|BB|BM|BS|BZ|CA|CK|DM|FJ|FK|FM|GB|GD|GG|GI|GU|GY|IE|IM|IO|JE|JM|KN|KY|LC|LR|MH|MP|MS|MU|NF|NR|NZ|PG|PN|PW|SB|SC|SG|SH|SL|SS|SZ|TC|TT|UM|US|VC|VG|VI|VU|WS|ZA|ZM|ZW|"

func BuiltinCatalog() (*Catalog, error) {
	return ReadCatalog(strings.NewReader(defaultRegions))
}

func ReadCatalog(input io.Reader) (*Catalog, error) {
	reader := csv.NewReader(input)
	reader.Comment = '#'
	header, err := reader.Read()
	if err != nil {
		return nil, fmt.Errorf("read time zone catalog header: %w", err)
	}
	countryColumn := 1
	switch strings.Join(header, ",") {
	case "timezone,countries":
	case "timezone,city,countries,latitude,longitude":
		countryColumn = 2
	default:
		return nil, fmt.Errorf("time zone catalog must start with timezone,countries or the legacy city CSV header")
	}
	catalog := &Catalog{countriesByZone: make(map[string]string)}
	for {
		row, err := reader.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read time zone catalog: %w", err)
		}
		zone, countries := row[0], row[countryColumn]
		if !zoneName.MatchString(zone) || !strings.Contains(zone, "/") {
			return nil, fmt.Errorf("invalid time zone catalog entry for %q", zone)
		}
		for country := range strings.SplitSeq(countries, "|") {
			if !countryCode.MatchString(country) {
				return nil, fmt.Errorf("invalid time zone catalog country %q for %s", country, zone)
			}
		}
		if _, exists := catalog.countriesByZone[zone]; exists {
			return nil, fmt.Errorf("duplicate time zone %s in catalog", zone)
		}
		catalog.countriesByZone[zone] = "|" + countries + "|"
	}
	if len(catalog.countriesByZone) == 0 {
		return nil, fmt.Errorf("time zone catalog is empty")
	}
	return catalog, nil
}

func (c *Catalog) Derive(record Record) (Plan, error) {
	countries, exists := c.countriesByZone[record.Timezone]
	if !exists {
		return Plan{}, fmt.Errorf("time zone %q is missing from the catalog", record.Timezone)
	}
	if _, err := time.LoadLocation(record.Timezone); err != nil {
		return Plan{}, fmt.Errorf("time zone %q is unavailable: %w", record.Timezone, err)
	}
	if !countryCode.MatchString(record.Country) ||
		!strings.Contains(countries, "|"+record.Country+"|") {
		return Plan{}, fmt.Errorf("country %q and time zone %q disagree in the catalog", record.Country, record.Timezone)
	}
	tag, err := language.Parse("und-" + record.Country)
	if err != nil {
		return Plan{}, fmt.Errorf("invalid locale region %q: %w", record.Country, err)
	}
	base, confidence := tag.Base()
	primary := base.String()
	if confidence == language.No || primary == "und" ||
		primary == "en" && !strings.Contains(englishRegions, "|"+record.Country+"|") {
		return Plan{}, fmt.Errorf("no supported primary language for %s", record.Country)
	}
	if record.Coordinates == nil || !record.Coordinates.Valid() {
		return Plan{}, fmt.Errorf("exit IP %s has no valid coordinates", record.IP)
	}
	return Plan{
		Lookup: record, Timezone: record.Timezone, Locale: primary + "-" + record.Country,
		GPS: *record.Coordinates, GPSCity: record.City, CoordinateData: record.Provider,
	}, nil
}
