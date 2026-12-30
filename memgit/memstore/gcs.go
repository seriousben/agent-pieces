package memstore

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"

	"cloud.google.com/go/storage"
	"google.golang.org/api/googleapi"
)

// GCSBucket implements Bucket over Google Cloud Storage.
//
// Every write uses the JSON API's precondition path: a pointer write is
// create-only (ifGenerationMatch=0) or CAS (ifGenerationMatch=<generation>),
// and an object write is create-only because object keys are never reused.
// Precondition failures and missing objects are mapped with errors.As and
// errors.Is, never string matching.
type GCSBucket struct {
	client *storage.Client
	bucket string
}

// NewGCSBucket wraps a storage client and one bucket.
func NewGCSBucket(client *storage.Client, bucket string) (*GCSBucket, error) {
	if client == nil {
		return nil, fmt.Errorf("a storage client is required")
	}
	if bucket == "" {
		return nil, fmt.Errorf("a bucket name is required")
	}
	return &GCSBucket{client: client, bucket: bucket}, nil
}

// GetPointer reads the pointer and returns its generation number as the token.
func (b *GCSBucket) GetPointer(ctx context.Context, key string) ([]byte, string, error) {
	if err := ValidateKey(key); err != nil {
		return nil, "", err
	}
	r, err := b.client.Bucket(b.bucket).Object(key).NewReader(ctx)
	if err != nil {
		return nil, "", mapObjectErr(err)
	}
	defer func() { _ = r.Close() }()
	body, err := io.ReadAll(r)
	if err != nil {
		return nil, "", fmt.Errorf("reading pointer %s: %w", key, err)
	}
	return body, strconv.FormatInt(r.Attrs.Generation, 10), nil
}

// PutPointer writes the pointer under the token's precondition. token "" is
// create-only.
func (b *GCSBucket) PutPointer(ctx context.Context, key string, body []byte, token string) error {
	if err := ValidateKey(key); err != nil {
		return err
	}
	obj := b.client.Bucket(b.bucket).Object(key)
	cond, err := generationCondition(token)
	if err != nil {
		return err
	}
	w := obj.If(cond).NewWriter(ctx)
	if _, err := w.Write(body); err != nil {
		_ = w.Close()
		return fmt.Errorf("writing pointer %s: %w", key, err)
	}
	if err := w.Close(); err != nil {
		return mapCASErr(err)
	}
	return nil
}

// PutObject writes one object create-only.
func (b *GCSBucket) PutObject(ctx context.Context, key string, r io.Reader, _ int64) error {
	if err := ValidateKey(key); err != nil {
		return err
	}
	w := b.client.Bucket(b.bucket).Object(key).
		If(storage.Conditions{DoesNotExist: true}).
		NewWriter(ctx)
	if _, err := io.Copy(w, r); err != nil {
		_ = w.Close()
		return fmt.Errorf("writing object %s: %w", key, err)
	}
	if err := w.Close(); err != nil {
		return mapCASErr(err)
	}
	return nil
}

// GetObject opens one object for reading. The caller closes it.
func (b *GCSBucket) GetObject(ctx context.Context, key string) (io.ReadCloser, error) {
	if err := ValidateKey(key); err != nil {
		return nil, err
	}
	r, err := b.client.Bucket(b.bucket).Object(key).NewReader(ctx)
	if err != nil {
		return nil, mapObjectErr(err)
	}
	return r, nil
}

// DeleteObject deletes one object. A missing object is not an error.
func (b *GCSBucket) DeleteObject(ctx context.Context, key string) error {
	if err := ValidateKey(key); err != nil {
		return err
	}
	err := b.client.Bucket(b.bucket).Object(key).Delete(ctx)
	if err != nil && !errors.Is(err, storage.ErrObjectNotExist) {
		return fmt.Errorf("deleting object %s: %w", key, err)
	}
	return nil
}

func generationCondition(token string) (storage.Conditions, error) {
	if token == "" {
		return storage.Conditions{DoesNotExist: true}, nil
	}
	gen, err := strconv.ParseInt(token, 10, 64)
	if err != nil {
		return storage.Conditions{}, fmt.Errorf("generation token %q is not a number: %w", token, err)
	}
	return storage.Conditions{GenerationMatch: gen}, nil
}

// mapCASErr normalizes a precondition failure: 412 is ErrCASLost, and a
// missing object on a conditional write is also ErrCASLost (the pointer a
// writer saw is gone).
func mapCASErr(err error) error {
	var apiErr *googleapi.Error
	if errors.As(err, &apiErr) && apiErr.Code == 412 {
		return fmt.Errorf("%w: %v", ErrCASLost, err)
	}
	if errors.Is(err, storage.ErrObjectNotExist) || isNotFoundAPI(err) {
		return fmt.Errorf("%w: %v", ErrCASLost, err)
	}
	return err
}

func mapObjectErr(err error) error {
	if errors.Is(err, storage.ErrObjectNotExist) || isNotFoundAPI(err) {
		return ErrObjectNotExist
	}
	return err
}

func isNotFoundAPI(err error) bool {
	var apiErr *googleapi.Error
	return errors.As(err, &apiErr) && apiErr.Code == 404
}
