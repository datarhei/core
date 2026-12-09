package server

import "net/http"

type Server interface {
	ServeHTTP(w http.ResponseWriter, r *http.Request)
	HTTPStatus() map[string]uint64

	// CloseStreams ends the streaming responses, e.g. the event streams, such that a graceful
	// shutdown doesn't wait for them. Register it with http.Server.RegisterOnShutdown.
	CloseStreams()
}
