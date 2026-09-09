package http

import (
	"net/http"

	"github.com/sina-33/agentos/services/api/internal/domain"
	"github.com/sina-33/agentos/services/api/internal/service"
)

type registerRequest struct {
	Email            string `json:"email"`
	Password         string `json:"password"`
	DisplayName      string `json:"display_name"`
	OrganizationName string `json:"organization_name"`
}

type sessionResponse struct {
	AccessToken  string       `json:"access_token"`
	RefreshToken string       `json:"refresh_token"`
	ExpiresAt    string       `json:"expires_at"`
	TokenType    string       `json:"token_type"`
	User         userResponse `json:"user"`
}

type userResponse struct {
	ID          string `json:"id"`
	Email       string `json:"email"`
	DisplayName string `json:"display_name"`
}

func toSession(p *service.TokenPair) sessionResponse {
	return sessionResponse{
		AccessToken:  p.AccessToken,
		RefreshToken: p.RefreshToken,
		ExpiresAt:    p.ExpiresAt.UTC().Format("2006-01-02T15:04:05Z07:00"),
		TokenType:    "Bearer",
		User: userResponse{
			ID:          p.User.ID.String(),
			Email:       p.User.Email,
			DisplayName: p.User.DisplayName,
		},
	}
}

func (s *Server) handleRegister(w http.ResponseWriter, r *http.Request) {
	var req registerRequest
	if err := decodeJSON(r, maxJSONBody, &req); err != nil {
		writeError(w, r, s.log, err)
		return
	}
	pair, err := s.auth.Register(r.Context(), service.RegisterInput{
		Email:       req.Email,
		Password:    req.Password,
		DisplayName: req.DisplayName,
		OrgName:     req.OrganizationName,
		UserAgent:   r.UserAgent(),
	})
	if err != nil {
		writeError(w, r, s.log, err)
		return
	}
	writeJSON(w, http.StatusCreated, toSession(pair))
}

type loginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req loginRequest
	if err := decodeJSON(r, maxJSONBody, &req); err != nil {
		writeError(w, r, s.log, err)
		return
	}
	pair, err := s.auth.Login(r.Context(), req.Email, req.Password, r.UserAgent())
	if err != nil {
		writeError(w, r, s.log, err)
		return
	}
	writeJSON(w, http.StatusOK, toSession(pair))
}

type refreshRequest struct {
	RefreshToken string `json:"refresh_token"`
}

func (s *Server) handleRefresh(w http.ResponseWriter, r *http.Request) {
	var req refreshRequest
	if err := decodeJSON(r, maxJSONBody, &req); err != nil {
		writeError(w, r, s.log, err)
		return
	}
	if req.RefreshToken == "" {
		writeError(w, r, s.log, domain.Invalid("missing_token", "A refresh token is required."))
		return
	}
	pair, err := s.auth.Refresh(r.Context(), req.RefreshToken, r.UserAgent())
	if err != nil {
		writeError(w, r, s.log, err)
		return
	}
	writeJSON(w, http.StatusOK, toSession(pair))
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	var req refreshRequest
	if err := decodeJSON(r, maxJSONBody, &req); err != nil {
		writeError(w, r, s.log, err)
		return
	}
	if err := s.auth.Logout(r.Context(), req.RefreshToken); err != nil {
		writeError(w, r, s.log, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	u := service.UserFromContext(r.Context())
	writeJSON(w, http.StatusOK, userResponse{
		ID: u.ID.String(), Email: u.Email, DisplayName: u.DisplayName,
	})
}
