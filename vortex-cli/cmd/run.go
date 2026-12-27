package cmd

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/fatih/color"
	"github.com/spf13/cobra"
)

// ExecuteResponse must match ExecuteResponse in the API.
type ExecuteResponse struct {
	Output          interface{} `json:"output"`
	Logs            []LogEntry  `json:"logs"`
	ExecutionTimeMs uint64      `json:"execution_time_ms"`
}

// ExecuteError must match ScriptErrorResponse in the API.
type ExecuteError struct {
	Message string     `json:"message"`
	Logs    []LogEntry `json:"logs"`
}

type LogEntry struct {
	Level     string `json:"level"`
	Message   string `json:"message"`
	Timestamp string `json:"timestamp"`
}

var runCmd = &cobra.Command{
	Use:   "run <function_id>",
	Short: "Execute a deployed function",
	Long: `Executes a function by its ID and displays the result.

The function's console output and return value will be displayed.

Example:
  vortex run abc123-def456-...`,
	Args: cobra.ExactArgs(1),
	Run:  runFunction,
}

func init() {
	rootCmd.AddCommand(runCmd)
}

func runFunction(cmd *cobra.Command, args []string) {
	functionID := args[0]

	printInfo("Executing function %s...", functionID)
	fmt.Println()

	resp, err := postJSON("/execute/"+functionID, []byte("{}"), 60*time.Second)
	checkError(err, "Failed to connect to API")
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	checkError(err, "Failed to read response")

	if resp.StatusCode != http.StatusOK {
		var errResp ExecuteError
		if json.Unmarshal(body, &errResp) == nil && errResp.Message != "" {
			printLogs(errResp.Logs)
			fatal("Execution failed: %s", errResp.Message)
		}
		fatal("Execution failed with status %d: %s", resp.StatusCode, string(body))
	}

	var execResp ExecuteResponse
	err = json.Unmarshal(body, &execResp)
	checkError(err, "Failed to parse response")

	printLogs(execResp.Logs)

	resultHeader := color.New(color.FgGreen, color.Bold)
	resultHeader.Println("📦 Return Value:")
	fmt.Println()

	if execResp.Output != nil {
		prettyOutput, err := json.MarshalIndent(execResp.Output, "  ", "  ")
		if err == nil {
			fmt.Printf("  %s\n", string(prettyOutput))
		} else {
			fmt.Printf("  %v\n", execResp.Output)
		}
	} else {
		dimPrint("  (no return value)\n")
	}
	fmt.Println()

	timeColor := color.New(color.Faint)
	timeColor.Printf("⏱  Executed in %dms\n", execResp.ExecutionTimeMs)
}

func printLogs(logs []LogEntry) {
	if len(logs) == 0 {
		return
	}

	logHeader := color.New(color.FgYellow, color.Bold)
	logHeader.Println("📋 Console Output:")
	fmt.Println()

	for _, log := range logs {
		logColor := color.New(color.Faint)
		switch log.Level {
		case "error":
			logColor = color.New(color.FgRed)
		case "warn":
			logColor = color.New(color.FgYellow)
		case "info":
			logColor = color.New(color.FgCyan)
		}
		logColor.Printf("  [%s] %s\n", log.Level, log.Message)
	}
	fmt.Println()
}
