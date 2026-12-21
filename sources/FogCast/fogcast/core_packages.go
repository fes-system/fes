package fogcast

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"reflect"
	"regexp"
	"time"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/internal/kitpackages"
	"github.com/fes-system/fes/sources/software/protocol"
)

var packageIDPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

type InstalledCorePackage struct {
	corepackage.Inspection
	Entries       []catalog.CoreEntry `json:"entries"`
	Compatibility string              `json:"compatibility"`
}

type CoreCompatibility struct {
	protocol.CoreInspection
	Target   string `json:"target"`
	TargetID string `json:"target_id,omitempty"`
	State    string `json:"state"`
}

type coreEntryCatalog interface {
	CreateCoreEntry(context.Context, string, string, string) (catalog.CoreEntry, error)
	SelectCoreEntry(context.Context, string, string, string, string) (catalog.CoreEntry, error)
	CoreEntry(context.Context, string) (catalog.CoreEntry, error)
	CoreEntries(context.Context) ([]catalog.CoreEntry, error)
}

type coreFirmwareCatalog interface {
	coreMediaCatalog
	CreateFirmwareRequiredEntry(context.Context, string, string, string, []catalog.SlotMedia) (catalog.CoreEntry, error)
}

// corePackageStore holds the installed core packages. A desktop host uses its
// own corepackage.Store. A kit host ([core_packages] kit = true) uses
// kitpackages.View: the kit's durable store, then its factory packages.
type corePackageStore interface {
	Import(context.Context, int64, io.Reader) (corepackage.Inspection, bool, error)
	List(context.Context) ([]corepackage.Inspection, error)
	Inspect(context.Context, string) (corepackage.Inspection, error)
	Read(context.Context, string) (corepackage.Inspection, []byte, error)
}

const coreStoreUnavailableMessage = "core package storage is unavailable"

var kitCorePackagesLogf = log.Printf

// openKitCorePackages opens the kit's durable store and logs the outcome,
// because callers only see CORE_PACKAGE_STORE_UNAVAILABLE.
func openKitCorePackages(ctx context.Context) (*kitpackages.Store, error) {
	started := time.Now()
	store, err := kitpackages.OpenPersistentForHost(ctx, kitpackages.DefaultRoot)
	if err != nil {
		kitCorePackagesLogf("fogcast: kit core packages unavailable after %s: %v", time.Since(started).Round(time.Millisecond), err)
		return nil, err
	}
	kitCorePackagesLogf("fogcast: kit core packages open after %s", time.Since(started).Round(time.Millisecond))
	return store, nil
}

type coreInspectionClient interface {
	InspectCore(context.Context, int64, io.Reader) (protocol.CoreInspection, error)
}

func (s *Service) ImportCorePackage(ctx context.Context, size int64, body io.Reader) (corepackage.Inspection, bool, error) {
	if s.corePackages == nil {
		return corepackage.Inspection{}, false, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	inspection, created, err := s.corePackages.Import(ctx, size, body)
	if err != nil {
		code := protocol.CodeInternal
		if errors.Is(err, corepackage.ErrInvalidPackage) {
			code = protocol.CodeInvalidArchive
		}
		if errors.Is(err, kitpackages.ErrStoreUnavailable) {
			code = protocol.CodeCorePackageStoreUnavailable
		}
		return corepackage.Inspection{}, false, canonicalError(code, safeContextError(err))
	}
	return inspection, created, nil
}

func (s *Service) CorePackages(ctx context.Context) ([]InstalledCorePackage, error) {
	if s.corePackages == nil {
		return nil, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	values, err := s.corePackages.List(ctx)
	if errors.Is(err, kitpackages.ErrStoreUnavailable) {
		return nil, canonicalError(protocol.CodeCorePackageStoreUnavailable, safeContextError(err))
	}
	if errors.Is(err, kitpackages.ErrInvalidPackage) || errors.Is(err, kitpackages.ErrInvalidPackageID) {
		return nil, canonicalError(protocol.CodeBadRequest, nil)
	}
	if err != nil {
		return nil, canonicalError(protocol.CodeInternal, safeContextError(err))
	}
	entries, err := s.CoreEntries(ctx)
	if err != nil {
		return nil, err
	}
	result := make([]InstalledCorePackage, 0, len(values))
	for _, value := range values {
		item := InstalledCorePackage{Inspection: value, Entries: []catalog.CoreEntry{}, Compatibility: "unknown"}
		for _, entry := range entries {
			if entry.PackageID == value.PackageID {
				item.Entries = append(item.Entries, entry)
			}
		}
		result = append(result, item)
	}
	return result, nil
}

func (s *Service) CorePackage(ctx context.Context, id string) (corepackage.Inspection, error) {
	return s.installedCoreInspection(ctx, id)
}

// installedCoreInspection is readInstalledCore for callers that need only
// the descriptor; an unchanged archive is not read or hashed again.
func (s *Service) installedCoreInspection(ctx context.Context, id string) (corepackage.Inspection, error) {
	if err := s.installedCoreRequest(id); err != nil {
		return corepackage.Inspection{}, err
	}
	value, err := s.corePackages.Inspect(ctx, id)
	if err != nil {
		return corepackage.Inspection{}, installedCoreError(err)
	}
	return value, nil
}

func (s *Service) readInstalledCore(ctx context.Context, id string) (corepackage.Inspection, []byte, error) {
	if err := s.installedCoreRequest(id); err != nil {
		return corepackage.Inspection{}, nil, err
	}
	value, data, err := s.corePackages.Read(ctx, id)
	if err != nil {
		return corepackage.Inspection{}, nil, installedCoreError(err)
	}
	return value, data, nil
}

func (s *Service) installedCoreRequest(id string) error {
	if !packageIDPattern.MatchString(id) {
		return canonicalError(protocol.CodeBadRequest, nil)
	}
	if s.corePackages == nil {
		return canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	return nil
}

func installedCoreError(err error) error {
	if errors.Is(err, corepackage.ErrPackageNotFound) {
		return canonicalError(protocol.CodeROMNotFound, nil)
	}
	if errors.Is(err, kitpackages.ErrStoreUnavailable) {
		return canonicalError(protocol.CodeCorePackageStoreUnavailable, safeContextError(err))
	}
	if errors.Is(err, kitpackages.ErrInvalidPackage) || errors.Is(err, kitpackages.ErrInvalidPackageID) {
		return canonicalError(protocol.CodeBadRequest, nil)
	}
	return canonicalError(protocol.CodeInternal, safeContextError(err))
}

func (s *Service) CorePackageCompatibility(parent context.Context, id string) (CoreCompatibility, error) {
	ctx, cancel := serviceTimeout(parent, s.uploadTimeout)
	defer cancel()
	release, err := s.acquireLifecycle(ctx)
	if err != nil {
		return CoreCompatibility{}, err
	}
	defer release()
	return s.inspectInstalledCore(ctx, id)
}

// Caller holds lifecycle admission, excluding a target switch during inspection.
func (s *Service) inspectInstalledCore(ctx context.Context, id string) (CoreCompatibility, error) {
	value, data, err := s.readInstalledCore(ctx, id)
	if err != nil {
		return CoreCompatibility{}, err
	}
	if SessionTargetFromContext(ctx) != "" || s.protocolAdmissionEnabled() {
		if _, err = s.refreshTargetAdmission(ctx); err != nil {
			return CoreCompatibility{}, canonicalRemoteError(err, protocol.CodeMiSTerUnavailable)
		}
	}
	s.targetMu.RLock()
	defer s.targetMu.RUnlock()
	client, ok := s.clientForSessionContextLocked(ctx)
	if !ok {
		return CoreCompatibility{}, canonicalError(protocol.CodeMiSTerUnavailable, nil)
	}
	inspector, ok := client.(coreInspectionClient)
	if !ok {
		return CoreCompatibility{}, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	health, err := client.Health(ctx)
	if err != nil {
		return CoreCompatibility{}, canonicalRemoteError(err, protocol.CodeMiSTerUnavailable)
	}
	result, err := inspectInstalledPackageForClient(ctx, value, data, inspector)
	if err != nil {
		return CoreCompatibility{}, err
	}
	state := "incompatible"
	if result.Compatible {
		state = "compatible"
	}
	target := SessionTargetFromContext(ctx)
	if target == "" {
		target = s.selectedTarget
	}
	return CoreCompatibility{CoreInspection: result, Target: target, TargetID: health.TargetID, State: state}, nil
}

func (s *Service) inspectInstalledPackageForClient(ctx context.Context, id string, client coreInspectionClient) (protocol.CoreInspection, error) {
	value, data, err := s.readInstalledCore(ctx, id)
	if err != nil {
		return protocol.CoreInspection{}, err
	}
	return inspectInstalledPackageForClient(ctx, value, data, client)
}

func inspectInstalledPackageForClient(ctx context.Context, value corepackage.Inspection, data []byte, client coreInspectionClient) (protocol.CoreInspection, error) {
	result, err := client.InspectCore(ctx, int64(len(data)), bytes.NewReader(data))
	if err != nil {
		return protocol.CoreInspection{}, canonicalRemoteError(err, protocol.CodeMiSTerUnavailable)
	}
	if result.PackageID != value.PackageID || !reflect.DeepEqual(result.Descriptor, value.Descriptor) || result.Compatible != (result.CompatibilityError == nil) || !validPersistenceLayout(result.Descriptor, result.PersistenceLayout) {
		return protocol.CoreInspection{}, canonicalError(protocol.CodeMiSTerUnavailable, nil)
	}
	return result, nil
}
