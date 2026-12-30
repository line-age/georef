package upload

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	dbgen "github.com/line-age/georef/internal/db"
)

type repository struct {
	queries *dbgen.Queries
}

// NewRepository returns an Accessor backed by the given connection pool.
func NewRepository(pool *pgxpool.Pool) Accessor {
	return &repository{queries: dbgen.New(pool)}
}

func (repo *repository) Create(ctx context.Context, uploadRecord *Upload) error {
	_, err := repo.queries.CreateMultipartUpload(ctx, dbgen.CreateMultipartUploadParams{
		ID:          uploadRecord.ID,
		Title:       uploadRecord.Title,
		Institution: uploadRecord.Institution,
		SourceUrl:   uploadRecord.SourceURL,
		RightsNote:  uploadRecord.RightsNote,
		Public:      uploadRecord.Public,
		TotalParts:  int32(uploadRecord.TotalParts),
	})
	return err
}

func (repo *repository) GetByID(ctx context.Context, id string) (*Upload, error) {
	row, err := repo.queries.GetMultipartUpload(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound{ID: id}
	}
	if err != nil {
		return nil, err
	}
	return &Upload{
		ID:          row.ID,
		Title:       row.Title,
		Institution: row.Institution,
		SourceURL:   row.SourceUrl,
		RightsNote:  row.RightsNote,
		Public:      row.Public,
		TotalParts:  int(row.TotalParts),
	}, nil
}

func (repo *repository) RecordPart(ctx context.Context, uploadID string, partNumber int) error {
	return repo.queries.RecordUploadPart(ctx, dbgen.RecordUploadPartParams{
		UploadID:   uploadID,
		PartNumber: int32(partNumber),
	})
}

func (repo *repository) CountParts(ctx context.Context, uploadID string) (int, error) {
	count, err := repo.queries.CountReceivedParts(ctx, uploadID)
	return int(count), err
}

func (repo *repository) Delete(ctx context.Context, id string) error {
	return repo.queries.DeleteMultipartUpload(ctx, id)
}
