package fogcast

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/fes-system/fes/sources/software/protocol"
)

func stringPtr(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

func systemPtr(value protocol.System) *protocol.System {
	if value == "" {
		return nil
	}
	return &value
}

func ambiguousTargetMutationError(err error) bool {
	var ambiguous interface{ AmbiguousMutation() bool }
	if errors.As(err, &ambiguous) && ambiguous.AmbiguousMutation() {
		return true
	}
	var apiErr *protocol.APIError
	if errors.As(err, &apiErr) {
		return false
	}
	var transportErr *url.Error
	return errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) ||
		errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.As(err, &transportErr)
}

func serviceTimeout(parent context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if timeout <= 0 {
		return context.WithCancel(parent)
	}
	return context.WithTimeout(parent, timeout)
}

func canonicalRemoteError(err error, fallback protocol.ErrorCode) error {
	var apiErr *protocol.APIError
	if errors.As(err, &apiErr) {
		fallback = apiErr.Code
	}
	result := canonicalError(fallback, nil).(*protocol.APIError)
	applyRemoteDiagnostic(result, apiErr, err)
	if cause := safeContextError(err); cause != nil {
		return errors.Join(result, cause)
	}
	return result
}

func canonicalError(code protocol.ErrorCode, cause error) error {
	message := "FogCast operation failed"
	switch code {
	case protocol.CodeBadRequest:
		message = "FogCast request is invalid"
	case protocol.CodeUnauthorized:
		message = "target authentication failed"
	case protocol.CodeROMNotFound:
		message = "catalog game was not found"
	case protocol.CodeBusy:
		message = "another launch or stop transition is running"
	case protocol.CodeKitQuiet:
		message = "streams are paused for a performance test"
	case protocol.CodeKitStarting:
		message = "streams wait until the FES software has started"
	case protocol.CodeUnavailable:
		message = "configured software emulator core is unavailable"
	case protocol.CodeKitLeaseDenied:
		message = "Another session owns the target; release it from that session before retrying."
	case protocol.CodeKitLeaseBusy:
		message = "Another session is using this FES; release it from that session before retrying."
	case protocol.CodeUnsupportedSystem:
		message = "game system is unsupported"
	case protocol.CodeUnsupportedOperation:
		message = "requested operation is unsupported"
	case protocol.CodeInvalidROMPath:
		message = "target ROM path is invalid"
	case protocol.CodeSourceUnavailable:
		message = "game source is unavailable"
	case protocol.CodeCorePackageStoreUnavailable:
		message = coreStoreUnavailableMessage
	case protocol.CodeCorePackageNotFound:
		message = "core package is not installed"
	case protocol.CodeCoreSelectionConflict:
		message = "core selection changed; refresh before selecting"
	case protocol.CodeCorePackageSelected:
		message = "core package is currently selected"
	case protocol.CodeCorePackageInUse:
		message = "core package is currently in use"
	case protocol.CodeInvalidArchive:
		message = "game archive is invalid"
	case protocol.CodeTransferFailed:
		message = "content transfer failed"
	case protocol.CodeDigestMismatch:
		message = "content digest does not match its identity"
	case protocol.CodeContentNotCached:
		message = "content is not present in the verified target cache"
	case protocol.CodeCacheFull:
		message = "target cache has insufficient safe capacity"
	case protocol.CodeMiSTerUnavailable:
		message = "MiSTer is unavailable"
	case protocol.CodeCoreTimeout:
		message = "core transition timed out"
	case protocol.CodeUnrecognizedCore:
		message = "active core is unrecognized"
	case protocol.CodeCorruptData:
		message = "stored core data is corrupt"
	case protocol.CodeIncompatibleData:
		message = "stored or selected core data is incompatible"
	case protocol.CodeStaleRevision:
		message = "core package selection or data revision changed; refresh before retrying"
	case protocol.CodeSaveFailed:
		message = "core data could not be durably written; inspect status before retrying"
	case protocol.CodeVersionMismatch:
		message = "target API version is missing or unsupported; expected v1"
	case protocol.CodeInternal:
		message = "FogCast operation failed internally"
	default:
		code = protocol.CodeInternal
		message = "FogCast operation failed internally"
	}
	apiErr := &protocol.APIError{Code: code, Message: message}
	if cause == nil {
		return apiErr
	}
	return errors.Join(apiErr, cause)
}

func safeContextError(err error) error {
	switch {
	case errors.Is(err, context.Canceled):
		return context.Canceled
	case errors.Is(err, context.DeadlineExceeded):
		return context.DeadlineExceeded
	default:
		return nil
	}
}

func validatePrivateFilePath(path string) error {
	if path == "" || !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return errors.New("state file path must be clean and absolute")
	}
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&fs.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return errors.New("state file path is not a regular file")
	}
	return nil
}

func ensurePrivateDirectory(path string) error {
	if err := validatePrivateDirectoryPath(path); err != nil {
		return err
	}
	if err := os.MkdirAll(path, 0o700); err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode()&fs.ModeSymlink != 0 || !info.IsDir() {
		return errors.New("state directory is not a real directory")
	}
	if err := os.Chmod(path, 0o700); err != nil {
		return err
	}
	info, err = os.Lstat(path)
	if err != nil || !info.IsDir() || info.Mode()&fs.ModeSymlink != 0 || info.Mode().Perm() != 0o700 {
		return errors.Join(err, errors.New("state directory is not private"))
	}
	return nil
}

func validatePrivateDirectoryPath(path string) error {
	if path == "" || !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return errors.New("state directory path must be clean and absolute")
	}
	if filepath.Dir(path) == path {
		return errors.New("filesystem root cannot be used as a state directory")
	}
	return nil
}

func ensurePrivateRegularFile(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode()&fs.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return errors.New("state file is not a regular file")
	}
	if err := os.Chmod(path, 0o600); err != nil {
		return err
	}
	info, err = os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&fs.ModeSymlink != 0 || info.Mode().Perm() != 0o600 {
		return errors.Join(err, errors.New("state file is not private"))
	}
	return nil
}

func safeOpenError(message string, err error) error {
	if cause := safeContextError(err); cause != nil {
		return errors.Join(errors.New(message), cause)
	}
	return errors.New(message)
}
