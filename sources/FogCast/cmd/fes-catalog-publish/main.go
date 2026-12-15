// fes-catalog-publish manages Ed25519 signing keys, validates Catalog v2 specs
// and artifacts, stages content-addressed blobs, and verifies published feeds.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/internal/catalogpublish"
)

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: fes-catalog-publish keygen|channel-key|os-image|publish|verify [flags]")
	}
	switch args[0] {
	case "keygen":
		return runKeygen(args[1:], out)
	case "channel-key":
		return runChannelKey(args[1:], out)
	case "os-image":
		return runOSImage(args[1:], out)
	case "publish":
		return runPublish(args[1:], out)
	case "verify":
		return runVerify(args[1:], out)
	default:
		return fmt.Errorf("unknown subcommand %q (expected keygen, channel-key, os-image, publish, or verify)", args[0])
	}
}

func runKeygen(args []string, out io.Writer) error {
	flags := flag.NewFlagSet("keygen", flag.ContinueOnError)
	privatePath := flags.String("private", "", "output path for PKCS#8 Ed25519 private key PEM")
	publicPath := flags.String("public", "", "optional output path for 64-char hex Ed25519 public key")
	force := flags.Bool("force", false, "overwrite existing key files")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("unexpected positional arguments")
	}
	if *privatePath == "" {
		return errors.New("keygen requires --private")
	}
	info, err := catalogpublish.GenerateKeyPair(*privatePath, *publicPath, *force)
	if err != nil {
		return err
	}
	return writeJSON(out, info)
}

func runChannelKey(args []string, out io.Writer) error {
	flags := flag.NewFlagSet("channel-key", flag.ContinueOnError)
	rootKey := flags.String("root-key", "", "path to the source's pinned (root) Ed25519 private key")
	sourceID := flags.String("source-id", "", "catalog source id the kits use (the official one is org.fes.official)")
	channel := flags.String("channel", "", "channel the key may sign (stable, experimental, nightly)")
	pubkeySpec := flags.String("public-key", "", "channel signing public key (64-char hex or path to hex/PKIX PEM file)")
	serial := flags.Int64("serial", 0, "certificate serial; each rotation uses a higher serial")
	issuedAt := flags.String("issued-at", "", "optional RFC3339 timestamp override")
	outputDir := flags.String("output", "", "directory to write channel-key.json and channel-key.json.sig")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("unexpected positional arguments")
	}
	if *rootKey == "" || *sourceID == "" || *channel == "" || *pubkeySpec == "" || *outputDir == "" {
		return errors.New("channel-key requires --root-key, --source-id, --channel, --public-key, --serial and --output")
	}
	priv, err := catalogpublish.LoadPrivateKey(*rootKey)
	if err != nil {
		return err
	}
	pub, err := catalogpublish.LoadPublicKey(*pubkeySpec)
	if err != nil {
		return err
	}
	res, err := catalogpublish.IssueChannelKey(catalogpublish.ChannelKeyOptions{
		RootKey:   priv,
		SourceID:  *sourceID,
		Channel:   *channel,
		Serial:    *serial,
		PublicKey: pub,
		IssuedAt:  *issuedAt,
		OutputDir: *outputDir,
	})
	if err != nil {
		return err
	}
	return writeJSON(out, res)
}

func runPublish(args []string, out io.Writer) error {
	flags := flag.NewFlagSet("publish", flag.ContinueOnError)
	specPath := flags.String("spec", "", "input publisher .toml or .json spec")
	outputDir := flags.String("output", "", "output catalog directory")
	keyPath := flags.String("key", "", "path to Ed25519 private key (PKCS#8 PEM or hex)")
	baseDir := flags.String("base-dir", "", "base directory for relative paths in --spec (defaults to spec directory)")
	publishedAt := flags.String("published-at", "", "optional RFC3339 timestamp override")
	blobURLPrefix := flags.String("blob-url-prefix", "", "optional https:// URL prefix for published blob links")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("unexpected positional arguments")
	}
	if *specPath == "" || *outputDir == "" || *keyPath == "" {
		return errors.New("publish requires --spec, --output, and --key")
	}
	priv, err := catalogpublish.LoadPrivateKey(*keyPath)
	if err != nil {
		return err
	}
	res, err := catalogpublish.Publish(context.Background(), catalogpublish.PublishOptions{
		SpecPath:      *specPath,
		BaseDir:       *baseDir,
		OutputDir:     *outputDir,
		PrivateKey:    priv,
		PublishedAt:   *publishedAt,
		BlobURLPrefix: *blobURLPrefix,
	})
	if err != nil {
		return err
	}
	return writeJSON(out, res)
}

// runOSImage writes the fes.os-image descriptor for one OS image, for an
// os_images entry of a publisher spec (ADR 0012).
func runOSImage(args []string, out io.Writer) error {
	flags := flag.NewFlagSet("os-image", flag.ContinueOnError)
	linuxRelease := flags.String("linux-release", "", "appliance release directory holding release.json and rootfs.img")
	tamagoFIT := flags.String("tamago-fit", "", "DE25 TamaGo dual-boot FIT (installed as FES/UPLOAD.BIN)")
	version := flags.String("version", "", "TamaGo image version (Linux takes it from release.json)")
	revision := flags.String("fes-revision", "", "full FES commit the TamaGo image was built from")
	output := flags.String("output", "", "descriptor JSON to write")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *output == "" || (*linuxRelease == "") == (*tamagoFIT == "") {
		return errors.New("os-image requires --output and exactly one of --linux-release or --tamago-fit")
	}
	var (
		desc corecatalog.OSImageDescriptor
		err  error
	)
	if *linuxRelease != "" {
		if *version != "" || *revision != "" {
			return errors.New("--version and --fes-revision come from release.json for a Linux image")
		}
		desc, err = catalogpublish.LinuxImageDescriptor(*linuxRelease)
	} else {
		desc, err = catalogpublish.TamaGoImageDescriptor(*tamagoFIT, *version, *revision)
	}
	if err != nil {
		return err
	}
	raw, err := json.MarshalIndent(desc, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(*output, append(raw, '\n'), 0o644); err != nil {
		return err
	}
	return writeJSON(out, desc)
}

func runVerify(args []string, out io.Writer) error {
	flags := flag.NewFlagSet("verify", flag.ContinueOnError)
	dir := flags.String("dir", "", "published catalog directory containing index.json and index.json.sig")
	pubkeySpec := flags.String("pubkey", "", "Ed25519 public key (64-char hex or path to hex/PKIX PEM file)")
	delegated := flags.Bool("delegated", false, "--pubkey is the root key; verify the index against the channel key that --dir's channel-key.json certifies")
	channel := flags.String("channel", "", "optional expected channel (stable, experimental, nightly)")
	checkBlobs := flags.Bool("check-blobs", false, "verify every local relative blob size and sha256")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("unexpected positional arguments")
	}
	if *dir == "" || *pubkeySpec == "" {
		return errors.New("verify requires --dir and --pubkey")
	}
	pub, err := catalogpublish.LoadPublicKey(*pubkeySpec)
	if err != nil {
		return err
	}
	res, err := catalogpublish.Verify(context.Background(), catalogpublish.VerifyOptions{
		Dir:        *dir,
		PublicKey:  pub,
		Delegated:  *delegated,
		Channel:    *channel,
		CheckBlobs: *checkBlobs,
	})
	if err != nil {
		return err
	}
	return writeJSON(out, res)
}

func writeJSON(out io.Writer, value any) error {
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(value)
}
