package api

import (
	"errors"
	"net/http"

	"ratatosk/internal/auth"
	"ratatosk/internal/webhooks"
)

// webhookRoutes: the Integrations page's webhooks, admins only.
func (s *Server) webhookRoutes(admin func(string, handler)) {
	admin("GET /api/webhooks", func(r *http.Request, _ auth.User) (any, error) {
		hooks, err := s.Webhooks.List(r.Context())
		return map[string]any{"webhooks": hooks, "triggers": webhooks.Triggers}, err
	})
	admin("POST /api/webhooks", func(r *http.Request, u auth.User) (any, error) {
		var in webhooks.Input
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		id, err := s.Webhooks.Create(r.Context(), actor(u), in)
		if err != nil {
			return nil, webhookErr(err)
		}
		return map[string]int64{"id": id}, nil
	})
	admin("PUT /api/webhooks/{id}", func(r *http.Request, u auth.User) (any, error) {
		id, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		var in webhooks.Input
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return nil, webhookErr(s.Webhooks.Update(r.Context(), actor(u), id, in))
	})
	admin("DELETE /api/webhooks/{id}", func(r *http.Request, u auth.User) (any, error) {
		id, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		return nil, webhookErr(s.Webhooks.Delete(r.Context(), actor(u), id))
	})
	// test: a Test event to the URL given, else to the stored webhook's
	admin("POST /api/webhooks/test", func(r *http.Request, _ auth.User) (any, error) {
		var in struct {
			ID  int64  `json:"id"`
			URL string `json:"url"`
		}
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		if err := s.Webhooks.Test(r.Context(), in.ID, in.URL); err != nil {
			return nil, webhookErr(err)
		}
		return nil, nil
	})
}

func webhookErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, webhooks.ErrNotFound):
		return &Error{http.StatusNotFound, err.Error()}
	case errors.Is(err, webhooks.ErrName):
		return &Error{http.StatusConflict, err.Error()}
	}
	var inv webhooks.Invalid
	if errors.As(err, &inv) {
		return bad(inv.Error())
	}
	return err
}
