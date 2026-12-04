package region

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"time"
)

// IPWhois reads country, time zone and coordinates from one JSON response.
type IPWhois struct {
	client *http.Client
	log    *slog.Logger
}

func NewIPWhois(logger *slog.Logger) *IPWhois {
	client := &http.Client{
		Timeout: 12 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	return &IPWhois{client: client, log: logger}
}

func (p *IPWhois) Lookup(ctx context.Context, ip netip.Addr) (Record, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://ipwho.is/"+ip.String(), nil)
	if err != nil {
		return Record{}, fmt.Errorf("build IPWhois lookup request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	resp, err := p.client.Do(req)
	if err != nil {
		p.log.Error("IP lookup failed before a response", "exit_ip", ip, "error", err)
		return Record{}, fmt.Errorf("IPWhois lookup: %w", err)
	}
	defer resp.Body.Close()
	const maxResponse = 64 << 10
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if len(raw) > maxResponse {
		raw = raw[:maxResponse]
		err = fmt.Errorf("response exceeds %d bytes", maxResponse)
	}
	p.log.Info("IP lookup response", "exit_ip", ip, "status", resp.StatusCode, "raw_response", string(raw))
	if err != nil {
		return Record{}, fmt.Errorf("read IPWhois response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return Record{}, fmt.Errorf("IPWhois returned HTTP %d", resp.StatusCode)
	}
	var payload struct {
		IP        string   `json:"ip"`
		Country   string   `json:"country_code"`
		City      string   `json:"city"`
		Latitude  *float64 `json:"latitude"`
		Longitude *float64 `json:"longitude"`
		Success   bool     `json:"success"`
		Message   string   `json:"message"`
		Timezone  struct {
			ID string `json:"id"`
		} `json:"timezone"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return Record{}, fmt.Errorf("invalid IPWhois JSON: %w", err)
	}
	if !payload.Success {
		return Record{}, fmt.Errorf("IPWhois lookup failed: %q", payload.Message)
	}
	returned, err := netip.ParseAddr(payload.IP)
	if err != nil || returned.Unmap() != ip ||
		!countryCode.MatchString(payload.Country) || !zoneName.MatchString(payload.Timezone.ID) {
		return Record{}, fmt.Errorf("IPWhois response needs the requested IP, a country code and an IANA time zone")
	}
	if payload.Latitude == nil || payload.Longitude == nil {
		return Record{}, fmt.Errorf("IPWhois response is missing latitude or longitude")
	}
	point := Point{Latitude: *payload.Latitude, Longitude: *payload.Longitude}
	if !point.Valid() {
		return Record{}, fmt.Errorf("IPWhois response has out-of-range coordinates")
	}
	return Record{
		IP: ip, Country: payload.Country, Timezone: payload.Timezone.ID, Provider: "ipwhois",
		City: payload.City, Coordinates: &point,
	}, nil
}
