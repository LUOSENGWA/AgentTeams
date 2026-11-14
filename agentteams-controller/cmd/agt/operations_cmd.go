package main

import (
	"fmt"

	"github.com/spf13/cobra"
)

func operationsCmd() *cobra.Command {
	var output string
	cmd := &cobra.Command{
		Use:   "operations",
		Short: "Show the task-module operation catalog",
	}
	list := &cobra.Command{
		Use:   "list",
		Short: "List catalog operations (single source for HTTP/CLI/Skill)",
		RunE: func(cmd *cobra.Command, args []string) error {
			client := NewAPIClient()
			var resp struct {
				Version    string           `json:"version"`
				Module     string           `json:"module"`
				Operations []map[string]any `json:"operations"`
			}
			if err := client.DoJSON("GET", "/api/v1/operations", nil, &resp); err != nil {
				return fmt.Errorf("operations list: %w", err)
			}
			if output == "json" {
				printJSON(resp)
				return nil
			}
			fmt.Printf("catalog %s/%s: %d operations\n", resp.Module, resp.Version, len(resp.Operations))
			for _, op := range resp.Operations {
				fmt.Printf("  %-24s %-6s %s\n", fmt.Sprint(op["name"]), fmt.Sprint(op["method"]), fmt.Sprint(op["path"]))
			}
			return nil
		},
	}
	list.Flags().StringVarP(&output, "output", "o", "", "Output format (json)")
	cmd.AddCommand(list)
	return cmd
}
