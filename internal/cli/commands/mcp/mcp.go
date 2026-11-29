package mcp

import (
	"context"
	"errors"
	"fmt"

	"github.com/coreofscience/go-bibx/clients/openalex"
	"github.com/coreofscience/go-bibx/internal/utils"
	bibxmcp "github.com/coreofscience/go-bibx/mcp"
	"github.com/coreofscience/go-bibx/repository"
	"github.com/coreofscience/go-bibx/services"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/urfave/cli/v3"
)

// New creates the mcp server cli command.
func New() *cli.Command {
	return &cli.Command{
		Name:  "mcp",
		Usage: "Serve bibx to AI agents over the Model Context Protocol",
		Action: func(ctx context.Context, c *cli.Command) error {
			dbPath, ok := utils.GetDBPath(ctx)
			if !ok {
				return errors.New("database path not set")
			}

			db, err := repository.OpenAndMigrateSQLite(dbPath)
			if err != nil {
				return fmt.Errorf("failed to open database: %w", err)
			}
			defer func() {
				_ = db.Close()
			}()

			colSvc := services.NewCollectionService(db)
			anaSvc := services.NewAnalysisService(db, openalex.NewRestyClient())
			jobSvc := services.NewInquireJobService(db, anaSvc, services.WithJobContext(ctx))
			defer jobSvc.Close()

			if err := jobSvc.RecoverStale(ctx, 0); err != nil {
				return fmt.Errorf("failed to recover stale inquire jobs: %w", err)
			}

			server := bibxmcp.NewServer(colSvc, anaSvc, jobSvc)
			if err := server.Run(ctx, &mcp.StdioTransport{}); err != nil {
				return fmt.Errorf("failed to run mcp server: %w", err)
			}

			return nil
		},
	}
}
