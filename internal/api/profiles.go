package api

import (
	"context"
	"net/http"

	"ratatosk/internal/auth"
	"ratatosk/internal/library"
)

// The Profiles page (SPEC M10): TRaSH profiles per library, updates and
// format score overrides. Changes need UI-managed profiles (no profiles
// section in the config file); each answers with the page again.
func (s *Server) profileRoutes(view, admin func(string, handler)) {
	m := s.Profiles
	view("GET /api/profiles", func(r *http.Request, _ auth.User) (any, error) { return m.View(r.Context()) })
	view("GET /api/profiles/{library}/{id}/formats", func(r *http.Request, _ auth.User) (any, error) {
		return m.Formats(r.Context(), r.PathValue("library"), r.PathValue("id"))
	})
	change := func(pattern string, fn func(r *http.Request, a library.Actor, lib, id string) error) {
		admin(pattern, func(r *http.Request, u auth.User) (any, error) {
			if err := fn(r, actor(u), r.PathValue("library"), r.PathValue("id")); err != nil {
				return nil, err
			}
			return m.View(r.Context())
		})
	}
	for name, fn := range map[string]func(context.Context, library.Actor, string, string) error{
		"use": m.Use, "default": m.SetDefault, "update": m.Update,
	} {
		change("POST /api/profiles/{library}/{id}/"+name, func(r *http.Request, a library.Actor, lib, id string) error {
			return fn(r.Context(), a, lib, id)
		})
	}
	change("POST /api/profiles/{library}/{id}/stop", func(r *http.Request, a library.Actor, lib, id string) error {
		var req struct {
			MoveTo string `json:"moveTo"` // the profile its items go to; "": the default
		}
		if r.ContentLength != 0 {
			if err := decode(r, &req); err != nil {
				return err
			}
		}
		return m.Stop(r.Context(), a, lib, id, req.MoveTo)
	})
	change("PUT /api/profiles/{library}/{id}/overrides/{format}", func(r *http.Request, a library.Actor, lib, id string) error {
		var req struct {
			Score *int `json:"score"`
		}
		if err := decode(r, &req); err != nil {
			return err
		}
		if req.Score == nil {
			return bad("score is required")
		}
		return m.SetOverride(r.Context(), a, lib, id, r.PathValue("format"), req.Score)
	})
	change("DELETE /api/profiles/{library}/{id}/overrides/{format}", func(r *http.Request, a library.Actor, lib, id string) error {
		return m.SetOverride(r.Context(), a, lib, id, r.PathValue("format"), nil)
	})
	change("DELETE /api/profiles/{library}/{id}/overrides", func(r *http.Request, a library.Actor, lib, id string) error {
		return m.ResetOverrides(r.Context(), a, lib, id)
	})
}
