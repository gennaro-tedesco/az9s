package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime/debug"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"
	"github.com/pkg/browser"
)

const usage = `usage: az9s [--help | --version | --theme [name]]

  --help          show this help
  --version       show the commit of the installed binary
  --theme         list available themes
  --theme <name>  set the theme`

func version() error {
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, s := range info.Settings {
			if s.Key == "vcs.revision" {
				fmt.Println("version", revision(s.Value))
				return nil
			}
		}
		if v := info.Main.Version; v != "" && v != "(devel)" {
			fmt.Println("version", revision(v))
			return nil
		}
	}
	return errors.New("no installed binary found: version information unavailable")
}

// revision returns the short commit hash from a vcs revision or a module
// pseudo-version such as v0.0.0-20261217175854-9fdb08759976.
func revision(v string) string {
	h := strings.TrimSuffix(v, "+incompatible")
	h = h[strings.LastIndexByte(h, '-')+1:]
	if len(h) > 7 {
		h = h[:7]
	}
	return h
}

func exit(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "az9s:", err)
		os.Exit(1)
	}
	os.Exit(0)
}

func main() {
	switch args := os.Args[1:]; {
	case len(args) == 0:
	case args[0] == "--help" && len(args) == 1:
		fmt.Println(usage)
		exit(nil)
	case args[0] == "--version" && len(args) == 1:
		exit(version())
	case args[0] == "--theme" && len(args) == 1:
		exit(listThemes())
	case args[0] == "--theme" && len(args) == 2:
		exit(setTheme(args[1]))
	case strings.HasPrefix(args[0], "--theme=") && len(args) == 1:
		exit(setTheme(strings.TrimPrefix(args[0], "--theme=")))
	default:
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	cfg, _, err := loadConfig()
	if err != nil {
		exit(err)
	}
	p, _, err := resolveTheme(cfg)
	if err != nil {
		exit(err)
	}
	state, err := loadLocalState()
	if err != nil {
		exit(err)
	}
	browser.Stdout, browser.Stderr = io.Discard, io.Discard
	cli, err := azidentity.NewAzureCLICredential(nil)
	if err != nil {
		exit(err)
	}
	az := newAzure(cli)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	err = az.checkLogin(ctx)
	cancel()
	if err != nil {
		exit(err)
	}
	if _, err := tea.NewProgram(newModel(az, newStyles(p), state)).Run(); err != nil {
		exit(err)
	}
}
