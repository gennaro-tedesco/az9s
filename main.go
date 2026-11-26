package main

import (
	"fmt"
	"io"
	"os"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"
	"github.com/Azure/azure-sdk-for-go/sdk/security/keyvault/azsecrets"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob"
	"github.com/pkg/browser"
)

const usage = "usage: az9s [--theme [name]]"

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
	applyTheme(p)
	browser.Stdout, browser.Stderr = io.Discard, io.Discard
	cred, err := azidentity.NewDefaultAzureCredential(nil)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if _, err := tea.NewProgram(newModel(&azure{cred: cred, clients: map[string]*azblob.Client{}, vaults: map[string]*azsecrets.Client{}})).Run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
