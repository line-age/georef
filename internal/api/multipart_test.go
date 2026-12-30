package api_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/line-age/georef/internal/api"
	"github.com/line-age/georef/internal/sheet"
	"github.com/line-age/georef/internal/storage"
	"github.com/line-age/georef/internal/upload"
)

// newMultipartHandler returns a Handler with auth disabled and a 10 MB max part size.
func newMultipartHandler(t *testing.T) *api.Handler {
	t.Helper()
	pool := startTestDB(t)
	const oneGB = 1 << 30
	return api.New(
		sheet.NewRepository(pool),
		upload.NewRepository(pool),
		storage.NewLocalStore(t.TempDir()),
		nil, nil,
		api.Config{
			BaseURL:              "https://maps.example.com",
			IIIFImageAPIVersion:  2,
			IIIFImageAPILevel:    2,
			RetryAfterSeconds:    5,
			MultipartMemoryLimit: 32 << 20,
			MaxUploadSize:        oneGB,
			MaxPartSize:          10 << 20, // 10 MB — small enough to be fast in tests
		},
	)
}

// initiateUpload calls POST /uploads and returns the upload_id.
func initiateUpload(t *testing.T, handler *api.Handler, title string, totalParts int) string {
	t.Helper()
	body := fmt.Sprintf(`{"title":%q,"total_parts":%d}`, title, totalParts)
	req := httptest.NewRequest(http.MethodPost, "/uploads", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /uploads: want 201, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal initiate response: %v", err)
	}
	uploadID := resp["upload_id"]
	if uploadID == "" {
		t.Fatal("POST /uploads: want non-empty upload_id")
	}
	return uploadID
}

// sendPart calls PUT /uploads/{id}/parts/{n} with the given chunk.
func sendPart(t *testing.T, handler *api.Handler, uploadID string, partNumber int, chunk []byte) int {
	t.Helper()
	req := httptest.NewRequest(
		http.MethodPut,
		fmt.Sprintf("/uploads/%s/parts/%d", uploadID, partNumber),
		bytes.NewReader(chunk),
	)
	req.Header.Set("Content-Type", "application/octet-stream")
	rec := httptest.NewRecorder()
	handler.Routes().ServeHTTP(rec, req)
	return rec.Code
}

// completeTIFFUpload uploads a minimal valid TIFF across totalParts chunks and returns
// the complete response body. It uses makeTIFFFile so the assembled file passes type detection.
func completeTIFFUpload(t *testing.T, handler *api.Handler, title string, totalParts int) map[string]string {
	t.Helper()
	content := makeTIFFFile("multipart upload test content")
	uploadID := initiateUpload(t, handler, title, totalParts)

	// Split content evenly across parts.
	chunkSize := (len(content) + totalParts - 1) / totalParts
	for partNumber := 1; partNumber <= totalParts; partNumber++ {
		start := (partNumber - 1) * chunkSize
		end := start + chunkSize
		if end > len(content) {
			end = len(content)
		}
		if code := sendPart(t, handler, uploadID, partNumber, content[start:end]); code != http.StatusNoContent {
			t.Fatalf("part %d: want 204, got %d", partNumber, code)
		}
	}

	req := httptest.NewRequest(http.MethodPost, "/uploads/"+uploadID+"/complete", nil)
	rec := httptest.NewRecorder()
	handler.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("complete: want 202, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal complete response: %v", err)
	}
	return resp
}

// ── POST /uploads ─────────────────────────────────────────────────────────────

func TestInitiateUpload_ValidRequest_Returns201(t *testing.T) {
	handler := newMultipartHandler(t)
	uploadID := initiateUpload(t, handler, "Test Map", 3)
	if uploadID == "" {
		t.Error("want non-empty upload_id")
	}
}

func TestInitiateUpload_MissingTitle_Returns400(t *testing.T) {
	handler := newMultipartHandler(t)
	req := httptest.NewRequest(http.MethodPost, "/uploads", strings.NewReader(`{"total_parts":3}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("want 400, got %d", rec.Code)
	}
}

func TestInitiateUpload_ZeroTotalParts_Returns400(t *testing.T) {
	handler := newMultipartHandler(t)
	req := httptest.NewRequest(http.MethodPost, "/uploads", strings.NewReader(`{"title":"Test","total_parts":0}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("want 400, got %d", rec.Code)
	}
}

func TestInitiateUpload_InvalidJSON_Returns400(t *testing.T) {
	handler := newMultipartHandler(t)
	req := httptest.NewRequest(http.MethodPost, "/uploads", strings.NewReader("not json"))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("want 400, got %d", rec.Code)
	}
}

// ── PUT /uploads/{id}/parts/{n} ───────────────────────────────────────────────

func TestUploadPart_ValidPart_Returns204(t *testing.T) {
	handler := newMultipartHandler(t)
	uploadID := initiateUpload(t, handler, "Test Map", 2)
	if code := sendPart(t, handler, uploadID, 1, []byte("chunk content")); code != http.StatusNoContent {
		t.Errorf("want 204, got %d", code)
	}
}

func TestUploadPart_UnknownUploadID_Returns404(t *testing.T) {
	handler := newMultipartHandler(t)
	if code := sendPart(t, handler, "NOTEXIST", 1, []byte("chunk")); code != http.StatusNotFound {
		t.Errorf("want 404, got %d", code)
	}
}

func TestUploadPart_PartNumberExceedsTotalParts_Returns400(t *testing.T) {
	handler := newMultipartHandler(t)
	uploadID := initiateUpload(t, handler, "Test Map", 2)
	if code := sendPart(t, handler, uploadID, 3, []byte("chunk")); code != http.StatusBadRequest {
		t.Errorf("want 400, got %d", code)
	}
}

func TestUploadPart_InvalidPartNumber_Returns400(t *testing.T) {
	handler := newMultipartHandler(t)
	uploadID := initiateUpload(t, handler, "Test Map", 2)
	req := httptest.NewRequest(http.MethodPut, "/uploads/"+uploadID+"/parts/abc", bytes.NewReader([]byte("chunk")))
	rec := httptest.NewRecorder()
	handler.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("want 400, got %d", rec.Code)
	}
}

// ── POST /uploads/{id}/complete ──────────────────────────────────────────────

func TestCompleteUpload_AllPartsReceived_Returns202(t *testing.T) {
	handler := newMultipartHandler(t)
	resp := completeTIFFUpload(t, handler, "Test Map", 2)
	if resp["id"] == "" {
		t.Error("want non-empty id")
	}
	if resp["manifest_url"] == "" {
		t.Error("want non-empty manifest_url")
	}
	if resp["sheet_url"] == "" {
		t.Error("want non-empty sheet_url")
	}
}

func TestCompleteUpload_SinglePart_Returns202(t *testing.T) {
	handler := newMultipartHandler(t)
	resp := completeTIFFUpload(t, handler, "Single Part Map", 1)
	if resp["id"] == "" {
		t.Error("want non-empty id")
	}
}

func TestCompleteUpload_MissingParts_Returns409(t *testing.T) {
	handler := newMultipartHandler(t)
	uploadID := initiateUpload(t, handler, "Incomplete Map", 3)

	// Send only 2 of 3 parts.
	sendPart(t, handler, uploadID, 1, []byte("chunk one"))
	sendPart(t, handler, uploadID, 2, []byte("chunk two"))

	req := httptest.NewRequest(http.MethodPost, "/uploads/"+uploadID+"/complete", nil)
	rec := httptest.NewRecorder()
	handler.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Errorf("want 409, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestCompleteUpload_UnknownUploadID_Returns404(t *testing.T) {
	handler := newMultipartHandler(t)
	req := httptest.NewRequest(http.MethodPost, "/uploads/NOTEXIST/complete", nil)
	rec := httptest.NewRecorder()
	handler.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Errorf("want 404, got %d", rec.Code)
	}
}

func TestCompleteUpload_CreatesSheetAccessibleViaGetSheet(t *testing.T) {
	handler := newMultipartHandler(t)
	completeResp := completeTIFFUpload(t, handler, "Verifiable Map", 2)
	sheetID := completeResp["id"]

	req := httptest.NewRequest(http.MethodGet, "/sheets/"+sheetID, nil)
	rec := httptest.NewRecorder()
	handler.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /sheets/%s: want 200, got %d: %s", sheetID, rec.Code, rec.Body.String())
	}
	var sheetBody map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &sheetBody); err != nil {
		t.Fatalf("unmarshal sheet: %v", err)
	}
	if sheetBody["title"] != "Verifiable Map" {
		t.Errorf("want title %q, got %q", "Verifiable Map", sheetBody["title"])
	}
}
