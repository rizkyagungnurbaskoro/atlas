package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"text/tabwriter"
	"time"
)

type App struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Image  string `json:"image"`
	State  string `json:"state"`
	Status string `json:"status"`
}

const controllerURL = "http://127.0.0.1:9000"

func main() {
	if len(os.Args) < 3 {
		printUsage()
		os.Exit(1)
	}

	switch {
	case os.Args[1] == "apps" && os.Args[2] == "list":
		if err := listApps(); err != nil {
			fmt.Fprintln(os.Stderr, "Error:", err)
			os.Exit(1)
		}

	default:
		printUsage()
		os.Exit(1)
	}
}

func listApps() error {
	ctx, cancel := context.WithTimeout(
		context.Background(),
		10*time.Second,
	)
	defer cancel()

	req, err := http.NewRequestWithContext(
		ctx,
		http.MethodGet,
		controllerURL+"/apps",
		nil,
	)
	if err != nil {
		return err
	}

	client := &http.Client{
		Timeout: 10 * time.Second,
	}

	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("cannot connect to Atlas Controller: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("controller returned HTTP %d", resp.StatusCode)
	}

	var apps []App

	if err := json.NewDecoder(resp.Body).Decode(&apps); err != nil {
		return fmt.Errorf("decode applications: %w", err)
	}

	if len(apps) == 0 {
		fmt.Println("No Atlas-managed applications found.")
		return nil
	}

	writer := tabwriter.NewWriter(os.Stdout, 0, 0, 3, ' ', 0)

	fmt.Fprintln(writer, "NAME\tIMAGE\tSTATE\tSTATUS")

	for _, app := range apps {
		fmt.Fprintf(
			writer,
			"%s\t%s\t%s\t%s\n",
			strings.TrimPrefix(app.Name, "/"),
			app.Image,
			app.State,
			app.Status,
		)
	}

	return writer.Flush()
}

func printUsage() {
	fmt.Println("Atlas — Self-Hosted PaaS")
	fmt.Println()
	fmt.Println("Usage:")
	fmt.Println("  atlas apps list    List Atlas-managed applications")
}
