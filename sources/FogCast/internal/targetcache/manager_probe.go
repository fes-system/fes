package targetcache

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"

	"github.com/fes-system/fes/sources/software/protocol"
	"golang.org/x/sys/unix"
)

func (m *Manager) Probe(ctx context.Context, system protocol.System, key protocol.ContentKey) (protocol.CacheProbeResponse, *protocol.APIError) {
	id, path, apiErr := m.checkedPath(system, key)
	if apiErr != nil {
		return absentProbe(), apiErr
	}
	if err := ctx.Err(); err != nil {
		return absentProbe(), internalAPIError("cache verification was canceled")
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return absentProbe(), internalAPIError("cache verification was canceled")
	}
	entry, ok := m.entries[id]
	if !ok {
		return absentProbe(), nil
	}
	if entry.path != path || !m.directoriesIntact(system) {
		return absentProbe(), internalAPIError("cache directory identity changed")
	}
	directory := m.directories[system]
	info, err := directory.root.Lstat(entry.name)
	if err != nil {
		if os.IsNotExist(err) {
			m.removeEntry(id, entry)
			return absentProbe(), nil
		}
		return absentProbe(), internalAPIError("cache entry cannot be inspected")
	}
	if !m.reconcileStructuralEntry(id, &entry, info) {
		return absentProbe(), nil
	}
	stamp := fileStamp{info: info}
	if memo, ok := m.memos[id]; ok && sameStamp(memo.stamp, stamp) {
		if !m.directoriesIntact(system) {
			return absentProbe(), internalAPIError("cache directory identity changed")
		}
		if err := ctx.Err(); err != nil {
			return absentProbe(), internalAPIError("cache verification was canceled")
		}
		if !memo.verified {
			return absentProbe(), nil
		}
		return presentProbe(system, key, memo.size), nil
	}
	delete(m.memos, id)

	verified, size, stableStamp, apiErr := m.verify(ctx, system, id, entry, stamp)
	if apiErr != nil {
		return absentProbe(), apiErr
	}
	if stableStamp.info == nil {
		return absentProbe(), nil
	}
	if !m.directoriesIntact(system) {
		return absentProbe(), internalAPIError("cache directory identity changed")
	}
	m.memos[id] = verificationMemo{stamp: stableStamp, verified: verified, size: size}
	if !verified {
		m.logExcluded(system, "digest-mismatch", stableStamp.info)
		return absentProbe(), nil
	}
	return presentProbe(system, key, size), nil
}

func (m *Manager) Resolve(ctx context.Context, system protocol.System, content protocol.ContentIdentity) (Resolved, *protocol.APIError) {
	if err := protocol.ValidateContentIdentity(content); err != nil {
		return Resolved{}, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "content identity is invalid"}
	}
	_, path, apiErr := m.checkedPath(system, content.Key())
	if apiErr != nil {
		return Resolved{}, apiErr
	}
	if matches, apiErr := m.declaredSizeMatches(system, content.Key(), path, content.Size); apiErr != nil {
		return Resolved{}, apiErr
	} else if !matches {
		return Resolved{}, contentNotCachedError()
	}
	response, apiErr := m.Probe(ctx, system, content.Key())
	if apiErr != nil {
		return Resolved{}, apiErr
	}
	if !response.Present || response.Content == nil || response.Content.Size != content.Size {
		return Resolved{}, contentNotCachedError()
	}
	return Resolved{Root: m.root, Path: path}, nil
}

func (m *Manager) declaredSizeMatches(system protocol.System, key protocol.ContentKey, path string, declared int64) (bool, *protocol.APIError) {
	id := makeInventoryKey(system, key)
	m.mu.Lock()
	defer m.mu.Unlock()
	entry, ok := m.entries[id]
	if !ok {
		return false, nil
	}
	if entry.path != path || !m.directoriesIntact(system) {
		return false, internalAPIError("cache directory identity changed")
	}
	directory := m.directories[system]
	info, err := directory.root.Lstat(entry.name)
	if err != nil {
		if os.IsNotExist(err) {
			m.removeEntry(id, entry)
			return false, nil
		}
		return false, internalAPIError("cache entry cannot be inspected")
	}
	if !m.reconcileStructuralEntry(id, &entry, info) {
		return false, nil
	}
	return info.Size() == declared, nil
}

func contentNotCachedError() *protocol.APIError {
	return &protocol.APIError{
		Code:    protocol.CodeContentNotCached,
		Message: "requested content is not present in the verified cache",
	}
}

func (m *Manager) Usage() int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.usage
}

// CacheIndex is the lease-free ROM cache used/free snapshot plus inventory
// keys. Cover files under launcher-cache are not part of this tree.
func (m *Manager) CacheIndex() protocol.CacheIndex {
	m.mu.Lock()
	defer m.mu.Unlock()
	used := m.usage
	maxBytes := m.config.MaxBytes
	free := maxBytes - used
	if free < 0 {
		free = 0
	}
	entries := make([]protocol.CacheIndexEntry, 0, len(m.entries))
	for id, entry := range m.entries {
		entries = append(entries, protocol.CacheIndexEntry{
			System:    id.system,
			SHA256:    id.digest,
			Size:      entry.accountedSize,
			Extension: id.extension,
		})
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].System != entries[j].System {
			return entries[i].System < entries[j].System
		}
		if entries[i].SHA256 != entries[j].SHA256 {
			return entries[i].SHA256 < entries[j].SHA256
		}
		return entries[i].Extension < entries[j].Extension
	})
	return protocol.CacheIndex{UsedBytes: used, MaxBytes: maxBytes, FreeBytes: free, Entries: entries}
}

func (m *Manager) directoriesIntact(system protocol.System) bool {
	root, err := os.Lstat(m.root)
	boundRoot, boundErr := m.rootHandle.Stat(".")
	if err != nil || boundErr != nil || !root.IsDir() || !sameFileInfo(m.rootInfo, root) || !sameFileInfo(m.rootInfo, boundRoot) {
		return false
	}
	directory, ok := m.directories[system]
	if !ok {
		return false
	}
	current, err := m.rootHandle.Lstat(string(system))
	bound, boundErr := directory.root.Stat(".")
	return err == nil && boundErr == nil && current.IsDir() && sameFileInfo(directory.info, current) && sameFileInfo(directory.info, bound)
}

func (m *Manager) reconcileStructuralEntry(id inventoryKey, entry *inventoryEntry, info os.FileInfo) bool {
	newSize := knownSize(info)
	if newSize != entry.accountedSize {
		m.usage += newSize - entry.accountedSize
		entry.accountedSize = newSize
	}
	if !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > protocol.MaxStreamContentBytes {
		delete(m.entries, id)
		delete(m.memos, id)
		return false
	}
	m.entries[id] = *entry
	return true
}

func (m *Manager) removeEntry(id inventoryKey, entry inventoryEntry) {
	m.usage -= entry.accountedSize
	if m.usage < 0 {
		m.usage = 0
	}
	delete(m.entries, id)
	delete(m.memos, id)
}

func (m *Manager) verify(ctx context.Context, system protocol.System, id inventoryKey, entry inventoryEntry, before fileStamp) (bool, int64, fileStamp, *protocol.APIError) {
	file, err := m.openEntry(system, entry)
	if err != nil {
		m.reconcileAfterOpenFailure(system, id, entry)
		if _, stillPresent := m.entries[id]; !stillPresent {
			return false, 0, fileStamp{}, nil
		}
		return false, 0, fileStamp{}, internalAPIError("cache entry cannot be opened")
	}
	openedInfo, err := file.Stat()
	if err != nil || !openedInfo.Mode().IsRegular() || !sameStamp(before, fileStamp{info: openedInfo}) {
		_ = file.Close()
		m.reconcileAfterOpenFailure(system, id, entry)
		return false, 0, fileStamp{}, nil
	}

	hasher := sha256.New()
	buffer := make([]byte, 64<<10)
	var size int64
	for {
		if err := ctx.Err(); err != nil {
			_ = file.Close()
			return false, 0, fileStamp{}, internalAPIError("cache verification was canceled")
		}
		count, readErr := file.Read(buffer)
		if count > 0 {
			size += int64(count)
			if size > protocol.MaxStreamContentBytes {
				_ = file.Close()
				m.reconcileAfterOpenFailure(system, id, entry)
				return false, 0, fileStamp{}, nil
			}
			_, _ = hasher.Write(buffer[:count])
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			_ = file.Close()
			return false, 0, fileStamp{}, internalAPIError("cache entry cannot be read")
		}
	}
	afterOpenInfo, statErr := file.Stat()
	closeErr := file.Close()
	if statErr != nil || closeErr != nil {
		return false, 0, fileStamp{}, internalAPIError("cache entry verification could not finish")
	}
	directory, ok := m.directories[system]
	if !ok {
		return false, 0, fileStamp{}, internalAPIError("cache directory identity changed")
	}
	afterPathInfo, err := directory.root.Lstat(entry.name)
	if err != nil || !afterPathInfo.Mode().IsRegular() || !sameStamp(before, fileStamp{info: afterOpenInfo}) || !sameStamp(before, fileStamp{info: afterPathInfo}) || size != before.info.Size() {
		m.reconcileAfterOpenFailure(system, id, entry)
		return false, 0, fileStamp{}, nil
	}
	verified := fmt.Sprintf("%x", hasher.Sum(nil)) == id.digest
	return verified, size, fileStamp{info: afterPathInfo}, nil
}

func (m *Manager) reconcileAfterOpenFailure(system protocol.System, id inventoryKey, previous inventoryEntry) {
	directory, ok := m.directories[system]
	if !ok {
		return
	}
	info, err := directory.root.Lstat(previous.name)
	if err != nil {
		if os.IsNotExist(err) {
			m.removeEntry(id, previous)
		}
		return
	}
	entry := previous
	m.reconcileStructuralEntry(id, &entry, info)
}

func (m *Manager) openEntry(system protocol.System, entry inventoryEntry) (*os.File, error) {
	if m.openFile != nil {
		return m.openFile(entry.path)
	}
	directory, ok := m.directories[system]
	if !ok {
		return nil, errors.New("cache system directory is unavailable")
	}
	return openRegularAt(directory.root, entry.name, entry.path)
}

func sameStamp(left, right fileStamp) bool {
	if left.info == nil || right.info == nil {
		return false
	}
	return left.info.Size() == right.info.Size() &&
		left.info.Mode() == right.info.Mode() &&
		left.info.ModTime().Equal(right.info.ModTime()) &&
		os.SameFile(left.info, right.info)
}

func sameFileInfo(left, right os.FileInfo) bool {
	return left != nil && right != nil && os.SameFile(left, right)
}

func presentProbe(system protocol.System, key protocol.ContentKey, size int64) protocol.CacheProbeResponse {
	returnedSystem := system
	content := protocol.ContentIdentity{SHA256: key.SHA256, Size: size, Extension: key.Extension}
	return protocol.CacheProbeResponse{Present: true, System: &returnedSystem, Content: &content}
}

func openRegularAt(root *os.Root, name, displayPath string) (*os.File, error) {
	directory, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	fd, openErr := unix.Openat(int(directory.Fd()), name, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	closeErr := directory.Close()
	if openErr != nil {
		return nil, openErr
	}
	if closeErr != nil {
		_ = unix.Close(fd)
		return nil, closeErr
	}
	file := os.NewFile(uintptr(fd), displayPath)
	if file == nil {
		_ = unix.Close(fd)
		return nil, errors.New("cache file descriptor is invalid")
	}
	return file, nil
}
