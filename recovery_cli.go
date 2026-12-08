package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"

	"filippo.io/age"
	"github.com/mhsanaei/3x-ui/v2/web/service"
)

func recoveryCLI(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: recovery restore --bundle FILE [--identity FILE] [--apply [--start]]")
	}
	switch args[0] {
	case "uploaded":
		if len(args) != 2 {
			return errors.New("an uploaded backup bundle is required")
		}
		initLogger()
		return service.RunRecoveryUpload(args[1])
	case "key":
		public, private, err := service.RecoveryGenerateKeys()
		if err != nil {
			return err
		}
		fmt.Printf("# Recovery public key: %s\n%s\n", public, private)
		return nil
	case "restore":
		flags := flag.NewFlagSet("recovery restore", flag.ContinueOnError)
		path := flags.String("bundle", "", "backup ZIP, .parts.json manifest or older .age bundle")
		key := flags.String("identity", "", "private key for an older encrypted backup")
		root := flags.String("root", "/", "destination filesystem root")
		installed := flags.Bool("installed", false, "restore onto this installed panel and start its service")
		apply := flags.Bool("apply", false, "restore verified files to a clean destination")
		start := flags.Bool("start", false, "prepare the blank host and start the restored service")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if *path == "" {
			return errors.New("a backup bundle is required")
		}
		if *start && (!*apply || *root != "/" || os.Geteuid() != 0) {
			return errors.New("--start requires --apply on the root filesystem as root")
		}
		var identity age.Identity
		if *key != "" {
			var err error
			identity, err = service.RecoveryIdentity(*key)
			if err != nil {
				return err
			}
		}
		input, err := service.OpenRecoveryInput(*path)
		if err != nil {
			return err
		}
		defer input.Close()
		var manifest service.RecoveryManifest
		if *installed {
			if *apply || *start || *root != "/" || os.Geteuid() != 0 {
				return errors.New("--installed requires root and must be used on its own with --bundle")
			}
			initLogger()
			manifest, err = service.RestoreInstalledRecovery(input, identity)
		} else {
			manifest, err = service.RestoreRecovery(input, identity, *root, *apply)
		}
		if err != nil {
			return err
		}
		encoder := json.NewEncoder(os.Stdout)
		encoder.SetIndent("", "  ")
		if err := encoder.Encode(manifest); err != nil {
			return err
		}
		if *start {
			initLogger()
			return service.StartRestoredHost(manifest)
		}
		return nil
	default:
		return errors.New("unknown recovery command")
	}
}
