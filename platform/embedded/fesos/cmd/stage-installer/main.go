//go:build !tamago

// SPDX-License-Identifier: GPL-3.0-or-later
// stage-installer writes a fresh host staging directory, never a block device.
package main

import (
	"context"
	"crypto/rand"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/platform/embedded/fesos/agentapi"
	"github.com/fes-system/fes/platform/embedded/fesos/nativefabric"
	"github.com/fes-system/fes/platform/embedded/fesos/packagestore"
)

type selections []string

func (s *selections) String() string      { return fmt.Sprint([]string(*s)) }
func (s *selections) Set(id string) error { *s = append(*s, id); return nil }
func run() error {
	var ids selections
	export := flag.String("export", "", "Nano export directory")
	menu := flag.String("menu-export", "", "optional single-menu Nano export; prepare fresh launcher files and preallocated preferences")
	agentConfig := flag.String("agent-config", "", "private JSON file with this launcher's FogCast target_id, token and port")
	output := flag.String("output", "", "new staging directory (must not exist)")
	flag.Var(&ids, "id", "export entry ID to offer; repeat for multiple packages")
	catalogIndex := flag.String("catalog-index", "", "optional signed catalog v2 index.json; stage the verified entries of the offered cores as "+packagestore.CoreRecordsPath)
	catalogSignature := flag.String("catalog-signature", "", "detached base64 signature of --catalog-index (index.json.sig)")
	flag.Parse()
	if *export == "" || *output == "" || len(ids) == 0 || flag.NArg() != 0 {
		return fmt.Errorf("--export, --output and at least one --id are required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Second)
	defer cancel()
	var files map[string][]byte
	var err error
	if *menu != "" {
		files, err = nativefabric.BuildLauncherStaging(ctx, os.DirFS(*export), os.DirFS(*menu), ids)
	} else {
		files, err = nativefabric.BuildStagedCatalog(ctx, os.DirFS(*export), ids)
	}
	if err != nil {
		return err
	}
	if *catalogIndex != "" || *catalogSignature != "" {
		records, err := stagedCoreRecords(ctx, *export, ids, *catalogIndex, *catalogSignature)
		if err != nil {
			return err
		}
		// A present file, even an empty one, holds back every core it does
		// not name. Write none when the index names none of the offered
		// cores, so the launcher keeps listing them all.
		if len(records) == 0 {
			fmt.Printf("The catalog index lists none of the offered cores; no %s written\n", packagestore.CoreRecordsPath)
		} else {
			raw, err := corecatalog.EncodeCoreRecords(records)
			if err != nil {
				return err
			}
			files[packagestore.CoreRecordsPath] = raw
		}
	}
	if *agentConfig != "" {
		if *menu == "" {
			return fmt.Errorf("--agent-config requires --menu-export")
		}
		info, err := os.Stat(*agentConfig)
		if err != nil || !info.Mode().IsRegular() {
			return fmt.Errorf("agent configuration must be a regular file")
		}
		src, err := os.Open(*agentConfig)
		if err != nil {
			return err
		}
		defer src.Close()
		opened, err := src.Stat()
		if err != nil || !os.SameFile(info, opened) {
			return fmt.Errorf("agent configuration changed while opening")
		}
		raw, err := io.ReadAll(io.LimitReader(src, agentapi.MaxProvisioningBytes+1))
		if err != nil {
			return err
		}
		if _, err := agentapi.ParseProvisioning(raw); err != nil {
			return fmt.Errorf("invalid FogCast agent provisioning")
		}
		seed := make([]byte, packagestore.BootSeedBytes)
		if _, err := rand.Read(seed); err != nil {
			return err
		}
		files[packagestore.BootSeedPath] = seed
		files[agentapi.ProvisioningPath] = raw
	}
	if err = os.Mkdir(*output, 0700); err != nil {
		return err
	}
	var names []string
	for name := range files {
		if name != "FES/INSTALL.JSN" {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	names = append(names, "FES/INSTALL.JSN")
	for _, name := range names {
		if err = ctx.Err(); err != nil {
			return err
		}
		path := filepath.Join(*output, filepath.FromSlash(name))
		if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return err
		}
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		_, writeErr := f.Write(files[name])
		closeErr := f.Close()
		if writeErr != nil {
			return writeErr
		}
		if closeErr != nil {
			return closeErr
		}
	}
	fmt.Printf("Prepared %d staged packages; no install or hardware action\n", len(ids))
	return nil
}
// stagedCoreRecords verifies the official catalog index and matches the
// offered cores to its entries.
func stagedCoreRecords(ctx context.Context, export string, ids []string, indexPath, signaturePath string) ([]corecatalog.CoreRecord, error) {
	if indexPath == "" || signaturePath == "" {
		return nil, fmt.Errorf("--catalog-index and --catalog-signature go together")
	}
	raw, err := os.ReadFile(indexPath)
	if err != nil {
		return nil, err
	}
	sig, err := os.ReadFile(signaturePath)
	if err != nil {
		return nil, err
	}
	source := corecatalog.DefaultOfficialSource("stable")
	idx, err := corecatalog.VerifyIndexV2(raw, string(sig), source.PublicKey)
	if err != nil {
		return nil, fmt.Errorf("catalog index: %w", err)
	}
	if idx.PublisherID != source.ID {
		return nil, fmt.Errorf("catalog index: publisher %q is not %q", idx.PublisherID, source.ID)
	}
	// The settings sit beside the index in a feed; an index copied alone has none.
	dir := filepath.Dir(indexPath)
	options, err := os.ReadFile(filepath.Join(dir, corecatalog.CoreOptionsFile))
	if err == nil {
		optionsSig, err := os.ReadFile(filepath.Join(dir, corecatalog.CoreOptionsSigFile))
		if err != nil {
			return nil, err
		}
		if err := corecatalog.ApplyCoreOptions(&idx, options, string(optionsSig), source.PublicKey); err != nil {
			return nil, err
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	return nativefabric.StagedCoreRecords(ctx, os.DirFS(export), ids, idx, source.ID)
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
