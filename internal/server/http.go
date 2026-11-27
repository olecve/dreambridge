package server

import (
	"encoding/json"
	"net/http"
)

// withCORS adds the headers Local Dream's backend sends (main.cpp,
// set_default_headers) and answers every preflight with 204, so a browser
// page can call the adapter exactly as it calls the phone.
//
// Access-Control-Allow-Private-Network is one addition: Chrome sends a
// private-network preflight when a public page calls a LAN or localhost
// address. Local Dream's control port sends it too.
func withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Access-Control-Allow-Origin", "*")
		h.Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		h.Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-Image-Width, X-Image-Height, X-Upscaler-Path, X-Use-OpenCL")
		h.Set("Access-Control-Max-Age", "86400")
		h.Set("Access-Control-Allow-Private-Network", "true")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// writeError uses Local Dream's error body: {"error":{"message","type"}}.
func writeError(w http.ResponseWriter, status int, kind, message string) {
	writeJSON(w, status, map[string]any{"error": map[string]string{"message": message, "type": kind}})
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
