package decide

import "net/http"

// Writing a 503 does not excuse the return. This branch carries on as if the read had answered.
func (s *Server) gateWritesOutageAndContinues(w http.ResponseWriter, owner string) bool {
	if _, err := s.Runs.Count(owner); err != nil {
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
		return true // want `gateWritesOutageAndContinues answers true on a store error from seam.RunStore`
	}
	return true
}
