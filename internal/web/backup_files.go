package web

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"vps-node/internal/backup"
)

type backupUpload struct {
	file     *os.File
	digest   string
	password string
}

const (
	transferFilePrefix = ".transfer-"
	stagedFilePrefix   = ".staged-preview-"
)

func (operations *backupOperations) temporaryFile() (*os.File, error) {
	return operations.createWorkFile(transferFilePrefix)
}

func (operations *backupOperations) stagedPreviewFile() (*os.File, error) {
	return operations.createWorkFile(stagedFilePrefix)
}

func (operations *backupOperations) createWorkFile(prefix string) (*os.File, error) {
	if operations.directory == "" {
		return nil, errInternal("未配置备份目录")
	}
	return os.CreateTemp(filepath.Dir(operations.directory), prefix+"*.vnbak")
}

func cleanupStagedFiles(directory string) {
	if directory == "" {
		return
	}
	parent := filepath.Dir(directory)
	entries, err := os.ReadDir(parent)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if (len(name) > len(stagedFilePrefix) && name[:len(stagedFilePrefix)] == stagedFilePrefix) ||
			(len(name) > len(transferFilePrefix) && name[:len(transferFilePrefix)] == transferFilePrefix) {
			_ = os.Remove(filepath.Join(parent, name))
		}
	}
}

func discardBackup(file *os.File) {
	if file == nil {
		return
	}
	_ = file.Close()
	_ = os.Remove(file.Name())
}

func (operations *backupOperations) readUpload(writer http.ResponseWriter, request *http.Request) (backupUpload, error) {
	request.Body = http.MaxBytesReader(writer, request.Body, backup.MaxBytes+maxBodyBytes+(64<<10))
	reader, err := request.MultipartReader()
	if err != nil {
		return backupUpload{}, errInvalid("请上传备份文件")
	}
	file, err := operations.stagedPreviewFile()
	if err != nil {
		return backupUpload{}, err
	}
	upload := backupUpload{file: file}
	if err := upload.readParts(reader); err != nil {
		discardBackup(file)
		return backupUpload{}, err
	}
	return upload, nil
}

func (upload *backupUpload) readParts(reader *multipart.Reader) error {
	var hasPassword bool
	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				return err
			}
			return errInvalid("上传内容不完整")
		}
		name := part.FormName()
		if name == "file" && upload.digest == "" {
			hash := sha256.New()
			size, err := io.Copy(io.MultiWriter(upload.file, hash), io.LimitReader(part, backup.MaxBytes+1))
			if err != nil {
				return err
			}
			if size > backup.MaxBytes {
				return backup.ErrTooLarge
			}
			upload.digest = hex.EncodeToString(hash.Sum(nil))
			continue
		}
		if name != "password" || hasPassword {
			return errInvalid("上传字段无效或重复")
		}
		value, err := io.ReadAll(io.LimitReader(part, int64(maxBodyBytes)+1))
		if err != nil {
			return err
		}
		if len(value) > maxBodyBytes {
			return errTooLarge("上传字段过长")
		}
		upload.password = string(value)
		hasPassword = true
	}
	if upload.digest == "" {
		return errInvalid("缺少备份文件")
	}
	if err := validateBackupPassword(upload.password); err != nil {
		return err
	}
	_, err := upload.file.Seek(0, io.SeekStart)
	return err
}

func openVerifiedStagedFile(path, expectedDigest string) (*os.File, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, errConflict("预览暂存文件已失效，请重新预览备份")
	}
	hash := sha256.New()
	size, err := io.Copy(hash, io.LimitReader(file, backup.MaxBytes+1))
	if err != nil || size > backup.MaxBytes || hex.EncodeToString(hash.Sum(nil)) != expectedDigest {
		_ = file.Close()
		return nil, errConflict("预览暂存文件已失效，请重新预览备份")
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		_ = file.Close()
		return nil, err
	}
	return file, nil
}

func (handler *Handler) writeBackup(ctx context.Context, file *os.File, password string) error {
	if err := backup.Export(ctx, handler.db, handler.appKey, handler.identityKey, handler.panelVersion, password, file); err != nil {
		if errors.Is(err, backup.ErrTooLarge) {
			return err
		}
		return errInternal("备份生成失败，请检查存储空间及现有凭据")
	}
	_, err := file.Seek(0, io.SeekStart)
	return err
}

func (handler *Handler) safetyBackup(ctx context.Context, password string) (string, error) {
	directory := handler.backups.directory
	if err := os.MkdirAll(directory, 0700); err != nil {
		return "", err
	}
	metadata, err := os.Lstat(directory)
	if err != nil {
		return "", err
	}
	if !metadata.IsDir() {
		return "", errors.New("invalid backup directory")
	}
	file, err := os.CreateTemp(directory, ".safety-*.tmp")
	if err != nil {
		return "", err
	}
	defer discardBackup(file)
	if err := handler.writeBackup(ctx, file, password); err != nil {
		return "", err
	}
	if err := file.Sync(); err != nil {
		return "", err
	}
	if _, err := backup.Preview(ctx, file, password); err != nil {
		return "", err
	}
	if err := file.Close(); err != nil {
		return "", err
	}
	name := "before-restore-" + time.Now().UTC().Format("20060102-150405-") + rand.Text() + ".vnbak"
	path := filepath.Join(directory, name)
	if err := os.Rename(file.Name(), path); err != nil {
		return "", err
	}
	parent, err := os.Open(directory)
	if err != nil {
		return "", err
	}
	defer parent.Close()
	return path, parent.Sync()
}
