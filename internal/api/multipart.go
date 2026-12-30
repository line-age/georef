package api

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"
	"github.com/oklog/ulid/v2"

	"github.com/line-age/georef/internal/model"
	"github.com/line-age/georef/internal/upload"
)

const (
	msgUploadNotFound    = "upload not found"
	msgUploadIncomplete  = "not all parts have been received"
	msgPartTooLarge      = "part exceeds maximum upload size"
	msgInvalidPartNumber = "part_number must be a positive integer"
	msgInvalidTotalParts = "total_parts must be a positive integer"

	logMsgSavePartFailed   = "save upload part"
	logMsgAssembleFailed   = "assemble upload parts"
	logMsgDeletePartsFailed = "delete upload parts"
	logMsgCreateFromUpload  = "create sheet from multipart upload"
)

// initiateUploadRequest is the JSON body for POST /uploads.
type initiateUploadRequest struct {
	Title       string `json:"title"`
	Institution string `json:"institution"`
	SourceURL   string `json:"source_url"`
	RightsNote  string `json:"rights_note"`
	Public      *bool  `json:"public"`
	TotalParts  int    `json:"total_parts"`
}

// initiateUploadResponse is the JSON body returned on a successful initiation.
type initiateUploadResponse struct {
	UploadID string `json:"upload_id"`
}

// initiateUpload handles POST /uploads.
// The client declares how many parts it will send; the server returns an upload ID.
func (handler *Handler) initiateUpload(w http.ResponseWriter, r *http.Request) {
	var req initiateUploadRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}

	if req.Title == "" {
		writeError(w, http.StatusBadRequest, "title is required")
		return
	}
	if req.TotalParts <= 0 {
		writeError(w, http.StatusBadRequest, msgInvalidTotalParts)
		return
	}

	public := true
	if req.Public != nil {
		public = *req.Public
	}

	uploadRecord := &upload.Upload{
		ID:          ulid.Make().String(),
		Title:       req.Title,
		Institution: req.Institution,
		SourceURL:   req.SourceURL,
		RightsNote:  req.RightsNote,
		Public:      public,
		TotalParts:  req.TotalParts,
	}

	if err := handler.uploads.Create(r.Context(), uploadRecord); err != nil {
		slog.ErrorContext(r.Context(), "create multipart upload", "err", err)
		writeError(w, http.StatusInternalServerError, "failed to initiate upload")
		return
	}

	writeJSON(w, http.StatusCreated, initiateUploadResponse{UploadID: uploadRecord.ID})
}

// uploadPart handles PUT /uploads/{id}/parts/{n}.
// The body is the raw binary content of part n (1-indexed).
func (handler *Handler) uploadPart(w http.ResponseWriter, r *http.Request) {
	uploadID := chi.URLParam(r, "id")
	partNumber, err := strconv.Atoi(chi.URLParam(r, "n"))
	if err != nil || partNumber <= 0 {
		writeError(w, http.StatusBadRequest, msgInvalidPartNumber)
		return
	}

	uploadRecord, err := handler.uploads.GetByID(r.Context(), uploadID)
	if err != nil {
		var notFound upload.ErrNotFound
		if errors.As(err, &notFound) {
			writeError(w, http.StatusNotFound, msgUploadNotFound)
			return
		}
		slog.ErrorContext(r.Context(), "get upload for part", "id", uploadID, "err", err)
		writeError(w, http.StatusInternalServerError, "failed to retrieve upload")
		return
	}

	if partNumber > uploadRecord.TotalParts {
		writeError(w, http.StatusBadRequest, "part_number exceeds total_parts")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, handler.maxPartSize)
	if err := handler.store.SaveUploadPart(r.Context(), uploadID, partNumber, r.Body); err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			writeError(w, http.StatusRequestEntityTooLarge, msgPartTooLarge)
			return
		}
		slog.ErrorContext(r.Context(), logMsgSavePartFailed, "id", uploadID, "part", partNumber, "err", err)
		writeError(w, http.StatusInternalServerError, "failed to store part")
		return
	}

	if err := handler.uploads.RecordPart(r.Context(), uploadID, partNumber); err != nil {
		slog.ErrorContext(r.Context(), "record upload part", "id", uploadID, "part", partNumber, "err", err)
		writeError(w, http.StatusInternalServerError, "failed to record part")
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// completeUpload handles POST /uploads/{id}/complete.
// Assembles all parts in order, creates a sheet record, and queues the worker.
func (handler *Handler) completeUpload(w http.ResponseWriter, r *http.Request) {
	uploadID := chi.URLParam(r, "id")

	uploadRecord, err := handler.uploads.GetByID(r.Context(), uploadID)
	if err != nil {
		var notFound upload.ErrNotFound
		if errors.As(err, &notFound) {
			writeError(w, http.StatusNotFound, msgUploadNotFound)
			return
		}
		slog.ErrorContext(r.Context(), "get upload for complete", "id", uploadID, "err", err)
		writeError(w, http.StatusInternalServerError, "failed to retrieve upload")
		return
	}

	received, err := handler.uploads.CountParts(r.Context(), uploadID)
	if err != nil {
		slog.ErrorContext(r.Context(), "count upload parts", "id", uploadID, "err", err)
		writeError(w, http.StatusInternalServerError, "failed to count parts")
		return
	}
	if received < uploadRecord.TotalParts {
		writeError(w, http.StatusConflict, msgUploadIncomplete)
		return
	}

	// Open all parts in order and assemble as a single reader.
	parts := make([]io.Reader, uploadRecord.TotalParts)
	closers := make([]io.Closer, uploadRecord.TotalParts)
	for partNumber := 1; partNumber <= uploadRecord.TotalParts; partNumber++ {
		partReader, err := handler.store.OpenUploadPart(r.Context(), uploadID, partNumber)
		if err != nil {
			slog.ErrorContext(r.Context(), logMsgAssembleFailed, "id", uploadID, "part", partNumber, "err", err)
			closeAll(closers[:partNumber-1])
			writeError(w, http.StatusInternalServerError, "failed to assemble upload")
			return
		}
		parts[partNumber-1] = partReader
		closers[partNumber-1] = partReader
	}
	defer closeAll(closers)

	assembled := io.MultiReader(parts...)

	sheetID := ulid.Make().String()
	checksum, size, originalPath, err := handler.storeOriginalScan(r.Context(), sheetID, assembled)
	if err != nil {
		slog.ErrorContext(r.Context(), logMsgAssembleFailed, "id", uploadID, "sheet", sheetID, "err", err)
		writeError(w, http.StatusInternalServerError, msgStoreFailed)
		return
	}

	sheetRecord := &model.Sheet{
		ID:               sheetID,
		Title:            uploadRecord.Title,
		Institution:      uploadRecord.Institution,
		SourceURL:        uploadRecord.SourceURL,
		RightsNote:       uploadRecord.RightsNote,
		Public:           uploadRecord.Public,
		OriginalChecksum: checksum,
		OriginalSize:     size,
		OriginalPath:     originalPath,
	}

	if err := handler.sheets.Create(r.Context(), sheetRecord); err != nil {
		slog.ErrorContext(r.Context(), logMsgCreateFromUpload, "id", uploadID, "sheet", sheetID, "err", err)
		if cleanupErr := handler.store.DeleteOriginalScan(r.Context(), sheetID); cleanupErr != nil {
			slog.ErrorContext(r.Context(), logMsgCleanupOrphanScanFailed, "id", sheetID, "err", cleanupErr)
		}
		writeError(w, http.StatusInternalServerError, msgRecordFailed)
		return
	}

	// Clean up parts after the sheet is safely created.
	if err := handler.uploads.Delete(r.Context(), uploadID); err != nil {
		slog.ErrorContext(r.Context(), "delete upload record", "id", uploadID, "err", err)
	}
	if err := handler.store.DeleteUploadParts(r.Context(), uploadID); err != nil {
		slog.ErrorContext(r.Context(), logMsgDeletePartsFailed, "id", uploadID, "err", err)
	}

	writeJSON(w, http.StatusAccepted, uploadResponse{
		ID:          sheetID,
		SheetURL:    handler.baseURL + "/sheets/" + sheetID,
		IIIFBaseURL: handler.baseURL + "/iiif/" + sheetID,
		ManifestURL: handler.baseURL + "/iiif/" + sheetID + "/manifest",
	})
}

// closeAll closes a slice of closers, ignoring errors (called on cleanup paths).
func closeAll(closers []io.Closer) {
	for _, closer := range closers {
		if closer != nil {
			closer.Close() //nolint:errcheck
		}
	}
}
