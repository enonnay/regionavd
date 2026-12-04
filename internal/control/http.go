package control

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"time"
)

const OperationTimeout = 4 * time.Minute

type errorResponse struct {
	Error *Failure `json:"error"`
	State *State   `json:"state,omitempty"`
}

func Handler(service *Service) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil || host != "127.0.0.1" || len(r.Header.Values("Origin")) != 0 {
			reply(w, 403, errorResponse{Error: &Failure{Code: "local_only", Message: "use the loopback address with a local HTTP client"}})
			return
		}
		var method string
		switch r.URL.Path {
		case "/apply", "/reset":
			method = http.MethodPost
		case "/state":
			method = http.MethodGet
		default:
			reply(w, 404, errorResponse{Error: &Failure{Code: "not_found", Message: "unknown endpoint"}})
			return
		}
		if r.Method != method {
			w.Header().Set("Allow", method)
			reply(w, 405, errorResponse{Error: &Failure{Code: "method_not_allowed", Message: "use " + method}})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), OperationTimeout)
		defer cancel()
		var state State
		switch r.URL.Path {
		case "/apply":
			mediaType, _, headerErr := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if headerErr != nil || mediaType != "application/json" {
				reply(w, 415, errorResponse{Error: &Failure{Code: "unsupported_media_type", Message: "send application/json"}})
				return
			}
			var request struct {
				ExitIP string `json:"exit_ip"`
			}
			r.Body = http.MaxBytesReader(w, r.Body, 4096)
			decoder := json.NewDecoder(r.Body)
			decoder.DisallowUnknownFields()
			if decoder.Decode(&request) != nil || decoder.Decode(new(any)) != io.EOF || request.ExitIP == "" {
				reply(w, 400, errorResponse{Error: &Failure{Code: "invalid_request", Message: "expected one JSON object with exit_ip"}})
				return
			}
			state, err = service.Apply(ctx, request.ExitIP)
		case "/reset":
			if r.ContentLength != 0 {
				reply(w, 400, errorResponse{Error: &Failure{Code: "invalid_request", Message: "reset expects an empty body"}})
				return
			}
			state, err = service.Reset(ctx)
		case "/state":
			state, err = service.State(ctx)
		}
		if err == nil {
			reply(w, 200, state)
			return
		}
		var failure *Failure
		if !errors.As(err, &failure) {
			reply(w, 500, errorResponse{Error: &Failure{Code: "internal_error", Message: err.Error()}})
			return
		}
		status := map[string]int{
			"invalid_exit_ip": 400, "lookup_failed": 502, "unsupported_region": 422,
			"guest_failed": 502, "acceleration_unavailable": 503, "busy": 409, "verification_failed": 409,
		}[failure.Code]
		if status == 0 {
			status = 500
		}
		result := errorResponse{Error: failure}
		if state.Desired != nil {
			result.State = &state
		}
		reply(w, status, result)
	})
}

func reply(w http.ResponseWriter, status int, value any) {
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
