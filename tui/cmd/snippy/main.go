package main

import (
	"bufio"
	"fmt"
	"os"
	"strings"

	"github.com/MohamedElashri/snipo/tui/internal/api"
	"github.com/MohamedElashri/snipo/tui/internal/app"
	"github.com/MohamedElashri/snipo/tui/internal/config"
	"golang.org/x/term"
)

var (
	Version = "2.2.11"
	Commit  = "none"
)

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "config":
			if err := runConfigWizard(); err != nil {
				fmt.Fprintf(os.Stderr, "Error: %v\n", err)
				os.Exit(1)
			}
			return
		case "version", "-v", "--version":
			fmt.Printf("Snippy %s (%s)\n", Version, Commit)
			return
		}
	}

	if err := app.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
}

func runConfigWizard() error {
	reader := bufio.NewReader(os.Stdin)
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	fmt.Println("Snippy Configuration Wizard")
	fmt.Println("---------------------------")

	fmt.Printf("Server URL [%s]: ", cfg.ServerURL)
	url, _ := reader.ReadString('\n')
	url = strings.TrimSpace(url)
	if url != "" {
		cfg.ServerURL = url
	}
	if err := api.ValidateServerURL(cfg.ServerURL); err != nil {
		return err
	}

	keyHint := ""
	if cfg.APIKey != "" {
		keyHint = "(set)"
	}
	fmt.Printf("API Key %s: ", keyHint)
	var key string
	fd := int(os.Stdin.Fd())
	if term.IsTerminal(fd) {
		raw, err := term.ReadPassword(fd)
		fmt.Println()
		if err != nil {
			return fmt.Errorf("failed to read API key: %w", err)
		}
		key = strings.TrimSpace(string(raw))
	} else {
		line, err := reader.ReadString('\n')
		if err != nil && len(line) == 0 {
			return fmt.Errorf("failed to read API key: %w", err)
		}
		key = strings.TrimSpace(line)
	}
	if key != "" {
		cfg.APIKey = key
	}

	if err := cfg.Save(); err != nil {
		return fmt.Errorf("failed to save config: %w", err)
	}

	fmt.Println("Configuration saved successfully!")
	return nil
}
