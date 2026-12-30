package api_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/line-age/georef/internal/api"
	"github.com/line-age/georef/internal/auth"
	"github.com/line-age/georef/internal/sheet"
	"github.com/line-age/georef/internal/storage"
)

const testAPIToken = "test-api-token-abc123"

// newHandlerWithAuth returns a Handler wired with a real Authenticator and API_TOKEN set.
func newHandlerWithAuth(t *testing.T) *api.Handler {
	t.Helper()
	pool := startTestDB(t)
	authenticator := auth.New(auth.Config{
		AuthRequired:       true,
		GitHubClientID:     "test-client-id",
		GitHubClientSecret: "test-secret",
		AllowedTeams:       []string{"lineage/editors"},
		SessionKey:         make([]byte, 32),
		SecureCookies:      false,
		APIToken:           testAPIToken,
	})
	const oneGB = 1 << 30
	return api.New(sheet.NewRepository(pool), nil, storage.NewLocalStore(t.TempDir()), nil, authenticator, api.Config{
		BaseURL:              "https://maps.example.com",
		IIIFImageAPIVersion:  2,
		IIIFImageAPILevel:    2,
		RetryAfterSeconds:    5,
		MultipartMemoryLimit: 32 << 20,
		MaxUploadSize:        oneGB,
	})
}

func TestSheetAuth_ListRequiresLogin(t *testing.T) {
	handler := newHandlerWithAuth(t)

	t.Run("no_token_returns_401", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/sheets", nil)
		rec := httptest.NewRecorder()
		handler.Routes().ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("want 401, got %d: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("wrong_token_returns_401", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/sheets", nil)
		req.Header.Set("Authorization", "Bearer wrong-token")
		rec := httptest.NewRecorder()
		handler.Routes().ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("want 401, got %d", rec.Code)
		}
	})

	t.Run("valid_api_token_returns_200", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/sheets", nil)
		req.Header.Set("Authorization", "Bearer "+testAPIToken)
		rec := httptest.NewRecorder()
		handler.Routes().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Errorf("want 200, got %d: %s", rec.Code, rec.Body.String())
		}
	})
}

func TestSheetAuth_GetByIDRequiresLogin(t *testing.T) {
	handler := newHandlerWithAuth(t)

	t.Run("no_token_returns_401", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/sheets/01JEMKR9VXYZ0000000000000", nil)
		rec := httptest.NewRecorder()
		handler.Routes().ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("want 401, got %d: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("wrong_token_returns_401", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/sheets/01JEMKR9VXYZ0000000000000", nil)
		req.Header.Set("Authorization", "Bearer wrong-token")
		rec := httptest.NewRecorder()
		handler.Routes().ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("want 401, got %d", rec.Code)
		}
	})

	t.Run("valid_api_token_reaches_handler", func(t *testing.T) {
		// Unknown ID → 404, not 401 — confirms middleware passed the request through.
		req := httptest.NewRequest(http.MethodGet, "/sheets/01JEMKR9VXYZ0000000000000", nil)
		req.Header.Set("Authorization", "Bearer "+testAPIToken)
		rec := httptest.NewRecorder()
		handler.Routes().ServeHTTP(rec, req)
		if rec.Code == http.StatusUnauthorized {
			t.Errorf("valid token should reach the handler, got 401")
		}
		if rec.Code != http.StatusNotFound {
			t.Errorf("want 404 for unknown ID, got %d", rec.Code)
		}
	})
}
