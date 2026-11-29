package tools

import (
	"time"

	"github.com/coreofscience/go-bibx/mcp/internal/tools/analysis"
	"github.com/coreofscience/go-bibx/mcp/internal/tools/collections"
	"github.com/coreofscience/go-bibx/services"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Register all the tools in the given mcp server
func Register(
	server *mcp.Server,
	collectionService services.CollectionService,
	analysisService services.AnalysisService,
	inquireJobService services.InquireJobService,
	inquireWaitTimeout time.Duration,
) {
	collections.NewList(collectionService).Register(server)
	collections.NewShow(collectionService).Register(server)
	collections.NewInquire(inquireJobService, inquireWaitTimeout).Register(server)
	collections.NewInquireStatus(inquireJobService).Register(server)
	collections.NewDelete(collectionService).Register(server)
	analysis.NewTos(analysisService, collectionService).Register(server)
	analysis.NewSearch(analysisService, collectionService).Register(server)
	analysis.NewWorks(analysisService, collectionService).Register(server)
	analysis.NewBibtex(analysisService, collectionService).Register(server)
}
