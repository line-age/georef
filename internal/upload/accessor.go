package upload

import "context"

// Upload represents an in-progress multipart upload.
type Upload struct {
	ID          string
	Title       string
	Institution string
	SourceURL   string
	RightsNote  string
	Public      bool
	TotalParts  int
}

// Accessor is the data access contract for multipart uploads.
// Callers depend on this interface only; the concrete implementation is in upload_db.go.
type Accessor interface {
	// Create inserts a new multipart upload record.
	Create(ctx context.Context, upload *Upload) error

	// GetByID returns the upload with the given ID.
	// Returns ErrNotFound when the ID does not exist.
	GetByID(ctx context.Context, id string) (*Upload, error)

	// RecordPart marks a part as received.
	RecordPart(ctx context.Context, uploadID string, partNumber int) error

	// CountParts returns the number of parts received so far.
	CountParts(ctx context.Context, uploadID string) (int, error)

	// Delete removes the upload record and all its part records.
	Delete(ctx context.Context, id string) error
}

// ErrNotFound is returned by GetByID when the upload ID does not exist.
type ErrNotFound struct{ ID string }

func (e ErrNotFound) Error() string { return "upload not found: " + e.ID }
