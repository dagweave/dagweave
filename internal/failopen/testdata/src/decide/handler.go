package decide

import (
	"context"
	"errors"
	"net/http"

	"example.com/seam"
)

func writeError(w http.ResponseWriter, status int, msg string) {}

type Handler struct {
	Users seam.UserStore
	Teams seam.TeamStore
}

var errGone = errors.New("gone")

// userFold is the login-401 shape: a store read that can outage, answered as a 404.
func (h *Handler) userFold(w http.ResponseWriter, ctx context.Context, id string) {
	if _, err := h.Users.User(ctx, id); err != nil {
		writeError(w, http.StatusNotFound, "no such user") // want `userFold answers 404 on a store error from seam.UserStore`
		return
	}
	w.WriteHeader(http.StatusOK)
}

// Answering the outage with a 503 is reporting it, not folding it.
func (h *Handler) userOutage(w http.ResponseWriter, ctx context.Context, id string) {
	if _, err := h.Users.User(ctx, id); err != nil {
		writeError(w, http.StatusServiceUnavailable, "unavailable")
		return
	}
	w.WriteHeader(http.StatusOK)
}

// A 404 for the miss and a 503 for the outage, told apart, is not a fold.
func (h *Handler) userDiscriminated(w http.ResponseWriter, ctx context.Context, id string) {
	if _, err := h.Users.User(ctx, id); err != nil {
		if errors.Is(err, errGone) {
			writeError(w, http.StatusNotFound, "no such user")
		} else {
			writeError(w, http.StatusServiceUnavailable, "unavailable")
		}
		return
	}
	w.WriteHeader(http.StatusOK)
}

// A parse hands back an interface but reads nothing, so its error is a bad input to refuse, not a fold.
func (h *Handler) validate(w http.ResponseWriter, spec string) {
	if _, err := seam.Parse(spec); err != nil {
		writeError(w, http.StatusBadRequest, "bad schedule")
		return
	}
	w.WriteHeader(http.StatusOK)
}

// A store method reads across the boundary whether or not it takes a context.
func (h *Handler) teamFold(w http.ResponseWriter, owner string) {
	if _, err := h.Teams.Team(owner); err != nil {
		writeError(w, http.StatusNotFound, "no such team") // want `teamFold answers 404 on a store error from seam.TeamStore`
		return
	}
	w.WriteHeader(http.StatusOK)
}

func (h *Handler) loadUser(r *http.Request, id string) (seam.User, error) {
	return h.Users.User(r.Context(), id)
}

// A helper that takes the request reads through it like the store it wraps.
func (h *Handler) helperFold(w http.ResponseWriter, r *http.Request, id string) {
	if _, err := h.loadUser(r, id); err != nil {
		writeError(w, http.StatusNotFound, "no such user") // want `helperFold answers 404 on a store error from seam.UserStore`
		return
	}
	w.WriteHeader(http.StatusOK)
}

// A 503 for a later read does not excuse a 404 for an earlier one.
func (h *Handler) foldBeforeReport(w http.ResponseWriter, ctx context.Context, id string) {
	_, err := h.Users.User(ctx, id)
	if err != nil {
		writeError(w, http.StatusNotFound, "no such user") // want `foldBeforeReport answers 404 on a store error from seam.UserStore`
		return
	}
	_, err = h.Users.User(ctx, "manager")
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "unavailable")
		return
	}
	w.WriteHeader(http.StatusOK)
}

func failedToAsk(err error, misses ...error) bool {
	if err == nil {
		return false
	}
	for _, m := range misses {
		if errors.Is(err, m) {
			return false
		}
	}
	return true
}

// Asking whether the read failed before refusing the miss is the fix, not a fold.
func (h *Handler) userAskedFirst(w http.ResponseWriter, ctx context.Context, id string) {
	_, err := h.Users.User(ctx, id)
	if failedToAsk(err, errGone) {
		writeError(w, http.StatusServiceUnavailable, "unavailable")
		return
	}
	if err != nil {
		writeError(w, http.StatusNotFound, "no such user")
		return
	}
	w.WriteHeader(http.StatusOK)
}

// http.NotFound is a 404 however it is spelled.
func (h *Handler) notFoundFold(w http.ResponseWriter, r *http.Request, id string) {
	if _, err := h.Users.User(r.Context(), id); err != nil {
		http.NotFound(w, r) // want `notFoundFold answers 404 on a store error from seam.UserStore`
		return
	}
	w.WriteHeader(http.StatusOK)
}

// http.Error with a 403 is the same fold as writeError with one.
func (h *Handler) httpErrorFold(w http.ResponseWriter, ctx context.Context, id string) {
	if _, err := h.Users.User(ctx, id); err != nil {
		http.Error(w, "forbidden", http.StatusForbidden) // want `httpErrorFold answers 403 on a store error from seam.UserStore`
		return
	}
	w.WriteHeader(http.StatusOK)
}

// Testing for success and refusing below it is the same fold upside down.
func (h *Handler) invertedFallthrough(w http.ResponseWriter, ctx context.Context, id string) {
	_, err := h.Users.User(ctx, id)
	if err == nil {
		w.WriteHeader(http.StatusOK)
		return
	}
	writeError(w, http.StatusNotFound, "no such user") // want `invertedFallthrough answers 404 on a store error from seam.UserStore`
}

// So is refusing in the else.
func (h *Handler) invertedElse(w http.ResponseWriter, ctx context.Context, id string) {
	if _, err := h.Users.User(ctx, id); err == nil {
		w.WriteHeader(http.StatusOK)
	} else {
		writeError(w, http.StatusNotFound, "no such user") // want `invertedElse answers 404 on a store error from seam.UserStore`
	}
}

// Upside down with the miss told from the outage is still not a fold.
func (h *Handler) invertedDiscriminated(w http.ResponseWriter, ctx context.Context, id string) {
	_, err := h.Users.User(ctx, id)
	if err == nil {
		w.WriteHeader(http.StatusOK)
		return
	}
	if errors.Is(err, errGone) {
		writeError(w, http.StatusNotFound, "no such user")
		return
	}
	writeError(w, http.StatusServiceUnavailable, "unavailable")
}

// A fallback read binds the error again, so what follows answers that read and not the first.
func (h *Handler) invertedThenFallback(w http.ResponseWriter, ctx context.Context, id string) {
	_, err := h.Users.User(ctx, id)
	if err == nil {
		w.WriteHeader(http.StatusOK)
		return
	}
	_, err = h.Teams.Team(id)
	if err != nil {
		writeError(w, http.StatusNotFound, "no such team") // want `invertedThenFallback answers 404 on a store error from seam.TeamStore`
		return
	}
	w.WriteHeader(http.StatusOK)
}

// A deliberate one carries its verdict.
func (h *Handler) userAllowed(w http.ResponseWriter, ctx context.Context, id string) {
	if _, err := h.Users.User(ctx, id); err != nil {
		//failopen:allow userAllowed open=404 0326-the-error-that-became-an-answer.md -- the test's deliberate one
		writeError(w, http.StatusNotFound, "no such user")
		return
	}
	w.WriteHeader(http.StatusOK)
}
