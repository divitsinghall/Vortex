// Package cmd contains the commands of the vortex CLI.
package cmd

import (
	"fmt"
	"os"

	"github.com/fatih/color"
	"github.com/spf13/cobra"
)

var (
	apiURL string
)

var (
	successPrint = color.New(color.FgGreen, color.Bold).PrintfFunc()
	errorPrint   = color.New(color.FgRed, color.Bold).PrintfFunc()
	infoPrint    = color.New(color.FgCyan).PrintfFunc()
	dimPrint     = color.New(color.Faint).PrintfFunc()
)

var rootCmd = &cobra.Command{
	Use:   "vortex",
	Short: "Vortex CLI - Deploy and run serverless JavaScript functions",
	Long: `Vortex CLI is a command-line tool for the Vortex FaaS platform.

Deploy JavaScript functions to a Vortex server and run them.

Examples:
  vortex init                    # Create a sample function
  vortex deploy index.js         # Deploy a function
  vortex run <function_id>       # Execute a deployed function`,
}

func Execute() error {
	return rootCmd.Execute()
}

func init() {
	rootCmd.PersistentFlags().StringVar(&apiURL, "api", "http://localhost:8080", "Vortex API URL")
}

func printSuccess(format string, a ...interface{}) {
	successPrint("✓ "+format+"\n", a...)
}

func printError(format string, a ...interface{}) {
	errorPrint("✗ "+format+"\n", a...)
}

func printInfo(format string, a ...interface{}) {
	infoPrint("→ "+format+"\n", a...)
}

func fatal(format string, a ...interface{}) {
	printError(format, a...)
	os.Exit(1)
}

func checkError(err error, context string) {
	if err != nil {
		fatal("%s: %v", context, err)
	}
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func printBanner() {
	banner := color.New(color.FgMagenta, color.Bold)
	banner.Println(`
 __     __         _            
 \ \   / /__  _ __| |_ _____  __
  \ \ / / _ \| '__| __/ _ \ \/ /
   \ V / (_) | |  | ||  __/>  < 
    \_/ \___/|_|   \__\___/_/\_\`)
	fmt.Println()
}
