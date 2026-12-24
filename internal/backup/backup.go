package backup

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"filippo.io/age"

	"vps-node/internal/db"
	"vps-node/internal/repo"
	"vps-node/internal/secrets"
)

const (
	MaxBytes          = 1 << 30
	maxPlaintextBytes = 2 << 30
	maxRecord         = 8 << 20
	workFactor        = 16
	formatVersion     = 2
	legacyFormat      = 1
	identitySetting   = "backup.identity_key"
)

type ExportOptions struct {
	IncludeHistory bool
}

var (
	ErrTooLarge = errors.New("backup size limit exceeded")
	ErrInvalid  = errors.New("invalid backup or password")
)

type IncompatibleVersionError struct {
	FormatVersion  int
	SchemaVersion  int
	ExpectedFormat int
	ExpectedSchema int
}

func (err *IncompatibleVersionError) Error() string {
	return fmt.Sprintf(
		"incompatible backup version: format=%d schema=%d (want format=%d schema=%d)",
		err.FormatVersion, err.SchemaVersion, err.ExpectedFormat, err.ExpectedSchema,
	)
}

func (err *IncompatibleVersionError) Unwrap() error {
	return ErrInvalid
}

type Info struct {
	FormatVersion int              `json:"format_version"`
	PanelVersion  string           `json:"panel_version"`
	CreatedAt     time.Time        `json:"created_at"`
	Counts        map[string]int64 `json:"counts"`
}

type header struct {
	Format        string           `json:"format"`
	FormatVersion int              `json:"format_version"`
	SchemaVersion int              `json:"schema_version"`
	PanelVersion  string           `json:"panel_version"`
	CreatedAt     time.Time        `json:"created_at"`
	Identity      []byte           `json:"identity"`
	Sequences     map[string]int64 `json:"sequences"`
}

func LoadIdentity(ctx context.Context, database *sql.DB, appKey []byte) ([]byte, error) {
	stored, err := repo.New(database).GetSetting(ctx, identitySetting)
	if errors.Is(err, repo.ErrNotFound) {
		return bytes.Clone(appKey), nil
	}
	if err != nil {
		return nil, err
	}
	ciphertext, err := base64.StdEncoding.DecodeString(stored)
	if err != nil {
		return nil, secrets.ErrCiphertext
	}
	identity, err := secrets.Decrypt(appKey, ciphertext)
	if err != nil || len(identity) != 32 {
		return nil, secrets.ErrCiphertext
	}
	return identity, nil
}

type boundedWriter struct {
	output    io.Writer
	remaining int64
}

func (writer *boundedWriter) Write(data []byte) (int, error) {
	if int64(len(data)) > writer.remaining {
		return 0, ErrTooLarge
	}
	written, err := writer.output.Write(data)
	writer.remaining -= int64(written)
	if written != len(data) && err == nil {
		err = io.ErrShortWrite
	}
	return written, err
}

func Export(ctx context.Context, database *sql.DB, appKey, identityKey []byte, panelVersion, password string, output io.Writer) error {
	return ExportWithOptions(ctx, database, appKey, identityKey, panelVersion, password, output, ExportOptions{IncludeHistory: true})
}

func ExportWithOptions(ctx context.Context, database *sql.DB, appKey, identityKey []byte, panelVersion, password string, output io.Writer, options ExportOptions) error {
	if len(appKey) != 32 || len(identityKey) != 32 || len(panelVersion) > 256 {
		return ErrInvalid
	}
	recipient, err := age.NewScryptRecipient(password)
	if err != nil {
		return ErrInvalid
	}
	recipient.SetWorkFactor(workFactor)
	stream, err := age.Encrypt(&boundedWriter{output: output, remaining: MaxBytes}, recipient)
	if err != nil {
		return err
	}
	compressed := gzip.NewWriter(stream)
	plainOut := &boundedWriter{output: compressed, remaining: maxPlaintextBytes}
	tables, err := catalog()
	if err != nil {
		return err
	}
	transaction, err := database.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer transaction.Rollback()
	if err := validateBusiness(ctx, transaction); err != nil {
		return err
	}
	sequences, err := readSequences(ctx, transaction)
	if err != nil {
		return err
	}
	manifest := header{
		Format: "vps-node", FormatVersion: formatVersion, SchemaVersion: db.SchemaVersion,
		PanelVersion: panelVersion, CreatedAt: time.Now().UTC(), Identity: identityKey, Sequences: sequences,
	}
	encoder := json.NewEncoder(plainOut)
	if err := encoder.Encode(manifest); err != nil {
		return err
	}
	for _, table := range tables {
		if !options.IncludeHistory && table.isHistory() {
			if err := table.exportEmpty(plainOut); err != nil {
				return err
			}
			continue
		}
		if err := table.export(ctx, transaction, appKey, plainOut); err != nil {
			return err
		}
	}
	if err := transaction.Commit(); err != nil {
		return err
	}
	if err := compressed.Close(); err != nil {
		return err
	}
	return stream.Close()
}

// Snapshot holds an opened, header-verified backup stream ready for a single
// pass of preview or restore without repeating Scrypt key derivation.
type Snapshot struct {
	limited      *io.LimitedReader
	buffered     *bufio.Reader
	gzReader     *gzip.Reader
	plainLimited *io.LimitedReader
	scanner      *bufio.Scanner
	manifest     header
	consumed     bool
}

func (s *Snapshot) Close() error {
	if s.gzReader != nil {
		err := s.gzReader.Close()
		s.gzReader = nil
		return err
	}
	return nil
}

func Open(ctx context.Context, input io.Reader, password string) (*Snapshot, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	identity, err := age.NewScryptIdentity(password)
	if err != nil {
		return nil, ErrInvalid
	}
	identity.SetMaxWorkFactor(workFactor)
	limited := &io.LimitedReader{R: input, N: 4096}
	stream, err := age.Decrypt(limited, identity)
	if err != nil {
		return nil, ErrInvalid
	}
	limited.N += MaxBytes + 1 - 4096
	buffered := bufio.NewReaderSize(stream, 64<<10)
	magic, _ := buffered.Peek(2)
	isGzip := len(magic) == 2 && magic[0] == 0x1f && magic[1] == 0x8b
	var (
		plainReader io.Reader = buffered
		gzReader    *gzip.Reader
	)
	if isGzip {
		gzReader, err = gzip.NewReader(buffered)
		if err != nil {
			return nil, ErrInvalid
		}
		plainReader = gzReader
	}
	plainLimited := &io.LimitedReader{R: plainReader, N: maxPlaintextBytes + 1}
	scanner := bufio.NewScanner(plainLimited)
	scanner.Buffer(make([]byte, 64<<10), maxRecord)
	closeOnErr := func(cause error) (*Snapshot, error) {
		if gzReader != nil {
			_ = gzReader.Close()
		}
		return nil, cause
	}
	var manifest header
	if !scanner.Scan() || len(scanner.Bytes()) > 4096 || !json.Valid(scanner.Bytes()) {
		if limited.N == 0 || plainLimited.N == 0 {
			return closeOnErr(ErrTooLarge)
		}
		return closeOnErr(ErrInvalid)
	}
	decoder := json.NewDecoder(bytes.NewReader(scanner.Bytes()))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&manifest) != nil || manifest.Format != "vps-node" {
		return closeOnErr(ErrInvalid)
	}
	expectedFormat := legacyFormat
	if isGzip {
		expectedFormat = formatVersion
	}
	if manifest.FormatVersion != expectedFormat || manifest.SchemaVersion != db.SchemaVersion {
		return closeOnErr(&IncompatibleVersionError{
			FormatVersion:  manifest.FormatVersion,
			SchemaVersion:  manifest.SchemaVersion,
			ExpectedFormat: formatVersion,
			ExpectedSchema: db.SchemaVersion,
		})
	}
	if len(manifest.Identity) != 32 || len(manifest.PanelVersion) > 256 || manifest.CreatedAt.IsZero() || !validSequences(manifest.Sequences) {
		return closeOnErr(ErrInvalid)
	}
	return &Snapshot{
		limited:      limited,
		buffered:     buffered,
		gzReader:     gzReader,
		plainLimited: plainLimited,
		scanner:      scanner,
		manifest:     manifest,
	}, nil
}

func (s *Snapshot) consume(ctx context.Context, transaction *sql.Tx, appKey []byte) (Info, error) {
	if s.consumed {
		return Info{}, ErrInvalid
	}
	s.consumed = true
	tables, err := catalog()
	if err != nil {
		return Info{}, err
	}
	if transaction != nil {
		if err := clearBusiness(ctx, transaction, tables); err != nil {
			return Info{}, err
		}
	}
	counts := make(map[string]int64, len(tables))
	for _, table := range tables {
		count, err := table.read(ctx, transaction, appKey, s.scanner)
		if s.limited.N == 0 || s.plainLimited.N == 0 || errors.Is(s.scanner.Err(), bufio.ErrTooLong) {
			return Info{}, ErrTooLarge
		}
		if err != nil {
			return Info{}, err
		}
		counts[table.name] = count
	}
	if s.scanner.Scan() || s.scanner.Err() != nil || s.limited.N == 0 || s.plainLimited.N == 0 {
		if s.limited.N == 0 || s.plainLimited.N == 0 {
			return Info{}, ErrTooLarge
		}
		return Info{}, ErrInvalid
	}
	if s.gzReader != nil {
		err := s.gzReader.Close()
		s.gzReader = nil
		if err != nil {
			return Info{}, ErrInvalid
		}
		var trailing [1]byte
		n, err := s.buffered.Read(trailing[:])
		if n != 0 || (err != nil && !errors.Is(err, io.EOF)) {
			return Info{}, ErrInvalid
		}
	}
	return Info{
		FormatVersion: s.manifest.FormatVersion,
		PanelVersion:  s.manifest.PanelVersion,
		CreatedAt:     s.manifest.CreatedAt,
		Counts:        counts,
	}, nil
}

func (s *Snapshot) Restore(ctx context.Context, database *sql.DB, appKey []byte) ([]byte, error) {
	if len(appKey) != 32 {
		return nil, ErrInvalid
	}
	var identity []byte
	err := repo.Tx(ctx, database, func(transaction *sql.Tx) error {
		var previous int64
		if err := transaction.QueryRowContext(ctx, `SELECT COALESCE(MAX(revision),0) FROM server_revisions`).Scan(&previous); err != nil {
			return err
		}
		if _, err := s.consume(ctx, transaction, appKey); err != nil {
			return err
		}
		identity = s.manifest.Identity
		return finalize(ctx, transaction, appKey, s.manifest, previous)
	})
	if err != nil {
		return nil, err
	}
	return identity, nil
}

func Preview(ctx context.Context, input io.Reader, password string) (Info, error) {
	snapshot, err := Open(ctx, input, password)
	if err != nil {
		return Info{}, err
	}
	defer snapshot.Close()
	return snapshot.consume(ctx, nil, nil)
}

func Restore(ctx context.Context, database *sql.DB, appKey []byte, input io.Reader, password string) ([]byte, error) {
	if len(appKey) != 32 {
		return nil, ErrInvalid
	}
	snapshot, err := Open(ctx, input, password)
	if err != nil {
		return nil, err
	}
	defer snapshot.Close()
	return snapshot.Restore(ctx, database, appKey)
}
