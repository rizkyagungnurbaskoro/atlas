package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"text/tabwriter"
	"time"
	"unicode"

	"github.com/rizkyagungnurbaskoro/atlas/internal/apiauth"
	"github.com/rizkyagungnurbaskoro/atlas/internal/controladdr"
)

// controllerBaseURL resolves the Controller base URL from
// ATLAS_CONTROLLER_URL, or the default http://127.0.0.1:9000 when it is
// unset. An invalid value is an error, never a fallback; the error does
// not contain the value.
func controllerBaseURL() (string, error) {
	return controladdr.LoadControllerURL(os.LookupEnv)
}

// unauthorizedHint is appended to errors for HTTP 401 responses. It never
// includes the token.
const unauthorizedHint = "controller requires a valid API token; set " +
	apiauth.EnvToken + " to the controller's token"

// errTokenNonLoopback is returned instead of a request that would send
// the API token anywhere but a plain-HTTP loopback Controller.
var errTokenNonLoopback = errors.New("refusing to send API token to non-loopback controller URL")

// newControllerRequest builds a request to the Atlas Controller. When
// ATLAS_API_TOKEN is set it is validated and sent as a Bearer token; an
// invalid value is an error and no request is built. As defence in depth,
// the token is only attached to an http URL whose host is 127.0.0.1,
// [::1] or localhost; any other URL is an error and no request is built.
// Errors never contain the token.
func newControllerRequest(ctx context.Context, method, rawURL string, body io.Reader) (*http.Request, error) {
	token, enabled, err := apiauth.LoadToken(os.LookupEnv)
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, method, rawURL, body)
	if err != nil {
		return nil, err
	}

	if enabled {
		// Only loopback IP literals: LoadControllerURL already turns
		// localhost into 127.0.0.1, so no lookup ever decides where the
		// token goes.
		if req.URL.Scheme != "http" || !controladdr.IsLoopbackIP(req.URL.Hostname()) {
			return nil, errTokenNonLoopback
		}

		req.Header.Set("Authorization", "Bearer "+token)
	}

	return req, nil
}

// newControllerClient returns the HTTP client for Controller requests.
// It never follows a redirect: the Controller never sends one, and
// following it could resend the Authorization header. The 3xx response
// is returned as is, so callers report it as a failed request.
func newControllerClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// terminalSafe escapes every control character in s (C0 including CR, LF
// and ESC, DEL, and C1) as \xNN or \uNNNN, so text from the Controller
// cannot move the cursor, change the terminal or forge output lines.
func terminalSafe(s string) string {
	if !strings.ContainsFunc(s, unicode.IsControl) {
		return s
	}

	var b strings.Builder
	for _, r := range s {
		switch {
		case !unicode.IsControl(r):
			b.WriteRune(r)
		case r < 0x80:
			fmt.Fprintf(&b, `\x%02x`, r)
		default:
			fmt.Fprintf(&b, `\u%04x`, r)
		}
	}
	return b.String()
}

// App represents a container returned by the Controller.
type App struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Image  string `json:"image"`
	State  string `json:"state"`
	Status string `json:"status"`
}

// AppDetail represents detailed application information.
type AppDetail struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Image   string `json:"image"`
	State   string `json:"state"`
	Running bool   `json:"running"`
	// RestartCount and Health are reported by controllers since M8.
	RestartCount *int   `json:"restart_count"`
	Health       string `json:"health"`
	// HardeningGaps is absent for hardened apps and older controllers.
	HardeningGaps []string `json:"hardening_gaps"`
}

// AppLogs represents application log output.
type AppLogs struct {
	App  string `json:"app"`
	Logs string `json:"logs"`
}

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(1)
	}

	var err error

	switch {
	case isVersionCommand(os.Args[1:]):
		err = printVersion(os.Stdout)

	case len(os.Args) == 2 && os.Args[1] == "init":
		err = initAtlas()

	case len(os.Args) == 3 &&
		os.Args[1] == "apps" &&
		os.Args[2] == "list":
		err = listApps()

	case len(os.Args) == 4 &&
		os.Args[1] == "apps" &&
		os.Args[2] == "inspect":
		err = inspectApp(os.Args[3])

	case len(os.Args) == 4 &&
		os.Args[1] == "apps" &&
		os.Args[2] == "logs":
		err = getAppLogs(os.Args[3])

	case len(os.Args) == 5 &&
		os.Args[1] == "apps" &&
		os.Args[2] == "deploy" &&
		os.Args[3] == "--file":
		err = deployApp(os.Args[4])

	case len(os.Args) == 5 &&
		os.Args[1] == "apps" &&
		os.Args[2] == "redeploy" &&
		os.Args[3] == "--file":
		err = redeployApp(os.Args[4])

	case len(os.Args) == 5 &&
		os.Args[1] == "apps" &&
		os.Args[2] == "rollback" &&
		os.Args[4] == "--yes":
		err = rollbackApp(os.Args[3])

	case len(os.Args) == 4 &&
		os.Args[1] == "apps" &&
		os.Args[2] == "stop":
		err = appAction(os.Args[3], "stop")

	case len(os.Args) == 4 &&
		os.Args[1] == "apps" &&
		os.Args[2] == "start":
		err = appAction(os.Args[3], "start")

	case len(os.Args) == 4 &&
		os.Args[1] == "apps" &&
		os.Args[2] == "restart":
		err = appAction(os.Args[3], "restart")

	case len(os.Args) == 5 &&
		os.Args[1] == "apps" &&
		os.Args[2] == "delete" &&
		os.Args[4] == "--yes":
		err = appAction(os.Args[3], "delete")

	default:
		printUsage()
		os.Exit(1)
	}

	if err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		// 1 for every failure, except 2 when a redeploy failed and the
		// previous version was not restored.
		os.Exit(exitCode(err))
	}
}

// getJSON makes a GET request to the Atlas Controller.
func getJSON(path string, destination any) error {
	baseURL, err := controllerBaseURL()
	if err != nil {
		return err
	}

	return getJSONAt(baseURL, path, destination)
}

func getJSONAt(baseURL, path string, destination any) error {
	ctx, cancel := context.WithTimeout(
		context.Background(),
		15*time.Second,
	)
	defer cancel()

	req, err := newControllerRequest(
		ctx,
		http.MethodGet,
		baseURL+path,
		nil,
	)
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}

	client := newControllerClient(15 * time.Second)

	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf(
			"cannot connect to Atlas Controller: %w",
			err,
		)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized {
		return fmt.Errorf(
			"Atlas Controller returned HTTP %d (%s): %s",
			resp.StatusCode,
			terminalSafe(resp.Status),
			unauthorizedHint,
		)
	}

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf(
			"Atlas Controller returned HTTP %d (%s)",
			resp.StatusCode,
			terminalSafe(resp.Status),
		)
	}

	if err := json.NewDecoder(resp.Body).Decode(destination); err != nil {
		return fmt.Errorf("decode Controller response: %w", err)
	}

	return nil
}

// listApps displays all Atlas-managed applications.
func listApps() error {
	var apps []App

	if err := getJSON("/apps", &apps); err != nil {
		return err
	}

	return printAppList(os.Stdout, apps)
}

// printAppList writes the list output. Every field comes from the
// Controller, so control characters are escaped (terminalSafe); a tab
// would also break the columns.
func printAppList(w io.Writer, apps []App) error {
	if len(apps) == 0 {
		fmt.Fprintln(w, "No Atlas-managed applications found.")
		return nil
	}

	writer := tabwriter.NewWriter(
		w,
		0, 0, 3, ' ', 0,
	)

	fmt.Fprintln(writer, "NAME\tIMAGE\tSTATE\tSTATUS")

	for _, app := range apps {
		fmt.Fprintf(
			writer,
			"%s\t%s\t%s\t%s\n",
			terminalSafe(strings.TrimPrefix(app.Name, "/")),
			terminalSafe(app.Image),
			terminalSafe(app.State),
			terminalSafe(app.Status),
		)
	}

	return writer.Flush()
}

// inspectApp retrieves detailed information for one application.
func inspectApp(name string) error {
	if name == "" {
		return fmt.Errorf("application name cannot be empty")
	}

	var app AppDetail

	path := "/apps/" + url.PathEscape(name)

	if err := getJSON(path, &app); err != nil {
		return err
	}

	printAppDetail(os.Stdout, app)

	return nil
}

// printAppDetail writes the inspect output. Restarts and Health are
// printed only when the controller reports them. Text fields from the
// Controller are escaped (terminalSafe).
func printAppDetail(w io.Writer, app AppDetail) {
	fmt.Fprintln(w, "Application Details")
	fmt.Fprintln(w, "-------------------")
	fmt.Fprintf(w, "ID:      %s\n", terminalSafe(app.ID))
	fmt.Fprintf(w, "Name:    %s\n", terminalSafe(strings.TrimPrefix(app.Name, "/")))
	fmt.Fprintf(w, "Image:   %s\n", terminalSafe(app.Image))
	fmt.Fprintf(w, "State:   %s\n", terminalSafe(app.State))
	fmt.Fprintf(w, "Running: %t\n", app.Running)
	if app.RestartCount != nil {
		fmt.Fprintf(w, "Restarts: %d\n", *app.RestartCount)
	}
	if health := readinessToken(app.Health); health != "" {
		fmt.Fprintf(w, "Health:  %s\n", health)
	}
	if len(app.HardeningGaps) > 0 {
		fmt.Fprintf(w, "Hardening gaps: %s (redeploy to apply)\n",
			terminalSafe(strings.Join(app.HardeningGaps, ", ")))
	}
}

// getAppLogs retrieves recent application logs.
func getAppLogs(name string) error {
	if name == "" {
		return fmt.Errorf("application name cannot be empty")
	}

	var result AppLogs

	path := "/apps/" + url.PathEscape(name) + "/logs"

	if err := getJSON(path, &result); err != nil {
		return err
	}

	printAppLogs(os.Stdout, result)

	return nil
}

// printAppLogs writes the logs output. The header's app reference is
// escaped (terminalSafe); the log content is the application's own
// output and is written unchanged.
func printAppLogs(w io.Writer, result AppLogs) {
	fmt.Fprintf(w, "Logs for %s\n", terminalSafe(result.App))
	fmt.Fprintln(w, "-------------------")

	if result.Logs == "" {
		fmt.Fprintln(w, "No logs available.")
		return
	}

	fmt.Fprint(w, result.Logs)

	if !strings.HasSuffix(result.Logs, "\n") {
		fmt.Fprintln(w)
	}
}

// printUsage displays available Atlas CLI commands.

func printUsage() {
	fmt.Println("Atlas — Self-Hosted PaaS")
	fmt.Println()
	fmt.Println("Usage:")
	fmt.Println("  atlas init                   Initialize Atlas infrastructure")
	fmt.Println("  atlas apps list              List applications")
	fmt.Println("  atlas apps inspect <name>    Inspect an application")
	fmt.Println("  atlas apps logs <name>       View application logs")
	fmt.Println("  atlas apps deploy --file <path>  Deploy an application")
	fmt.Println("  atlas apps stop <name>       Stop an application")
	fmt.Println("  atlas apps start <name>      Start an application")
	fmt.Println("  atlas apps restart <name>    Restart an application")
	fmt.Println("  atlas apps delete <name> --yes   Delete a stopped application")
	fmt.Println("  atlas apps redeploy --file <path>  Replace an application, rolling back unless it becomes ready")
	fmt.Println("  atlas apps rollback <name> --yes   Restore the previous version after an incomplete redeploy")
	fmt.Println("  atlas version                Print the Atlas version")
}
