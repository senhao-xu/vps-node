package backup

import (
	"bufio"
	"bytes"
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
	MaxBytes        = 1 << 30
	maxRecord       = 8 << 20
	workFactor      = 16
	formatVersion   = 1
	identitySetting = "backup.identity_key"
)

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
	encoder := json.NewEncoder(stream)
	if err := encoder.Encode(manifest); err != nil {
		return err
	}
	for _, table := range tables {
		if err := table.export(ctx, transaction, appKey, stream); err != nil {
			return err
		}
	}
	if err := transaction.Commit(); err != nil {
		return err
	}
	return stream.Close()
}

func Preview(ctx context.Context, input io.Reader, password string) (Info, error) {
	info, _, err := readSnapshot(ctx, input, password, nil, nil)
	return info, err
}

func Restore(ctx context.Context, database *sql.DB, appKey []byte, input io.Reader, password string) ([]byte, error) {
	if len(appKey) != 32 {
		return nil, ErrInvalid
	}
	var identity []byte
	err := repo.Tx(ctx, database, func(transaction *sql.Tx) error {
		var previous int64
		if err := transaction.QueryRowContext(ctx, `SELECT COALESCE(MAX(revision),0) FROM server_revisions`).Scan(&previous); err != nil {
			return err
		}
		_, manifest, err := readSnapshot(ctx, input, password, transaction, appKey)
		if err != nil {
			return err
		}
		identity = manifest.Identity
		return finalize(ctx, transaction, appKey, manifest, previous)
	})
	if err != nil {
		return nil, err
	}
	return identity, nil
}

func readSnapshot(ctx context.Context, input io.Reader, password string, transaction *sql.Tx, appKey []byte) (Info, header, error) {
	if err := ctx.Err(); err != nil {
		return Info{}, header{}, err
	}
	identity, err := age.NewScryptIdentity(password)
	if err != nil {
		return Info{}, header{}, ErrInvalid
	}
	identity.SetMaxWorkFactor(workFactor)
	limited := &io.LimitedReader{R: input, N: 4096}
	stream, err := age.Decrypt(limited, identity)
	if err != nil {
		return Info{}, header{}, ErrInvalid
	}
	limited.N += MaxBytes + 1 - 4096
	scanner := bufio.NewScanner(stream)
	scanner.Buffer(make([]byte, 64<<10), maxRecord)
	var manifest header
	if !scanner.Scan() || len(scanner.Bytes()) > 4096 || !json.Valid(scanner.Bytes()) {
		return Info{}, header{}, ErrInvalid
	}
	decoder := json.NewDecoder(bytes.NewReader(scanner.Bytes()))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&manifest) != nil || manifest.Format != "vps-node" {
		return Info{}, header{}, ErrInvalid
	}
	if manifest.FormatVersion != formatVersion || manifest.SchemaVersion != db.SchemaVersion {
		return Info{}, header{}, &IncompatibleVersionError{
			FormatVersion:  manifest.FormatVersion,
			SchemaVersion:  manifest.SchemaVersion,
			ExpectedFormat: formatVersion,
			ExpectedSchema: db.SchemaVersion,
		}
	}
	if len(manifest.Identity) != 32 || len(manifest.PanelVersion) > 256 || manifest.CreatedAt.IsZero() || !validSequences(manifest.Sequences) {
		return Info{}, header{}, ErrInvalid
	}
	tables, err := catalog()
	if err != nil {
		return Info{}, header{}, err
	}
	if transaction != nil {
		if err := clearBusiness(ctx, transaction, tables); err != nil {
			return Info{}, header{}, err
		}
	}
	counts := make(map[string]int64, len(tables))
	for _, table := range tables {
		count, err := table.read(ctx, transaction, appKey, scanner)
		if limited.N == 0 || errors.Is(scanner.Err(), bufio.ErrTooLong) {
			return Info{}, header{}, ErrTooLarge
		}
		if err != nil {
			return Info{}, header{}, err
		}
		counts[table.name] = count
	}
	if scanner.Scan() || scanner.Err() != nil || limited.N == 0 {
		return Info{}, header{}, ErrInvalid
	}
	return Info{FormatVersion: manifest.FormatVersion, PanelVersion: manifest.PanelVersion, CreatedAt: manifest.CreatedAt, Counts: counts}, manifest, nil
}
