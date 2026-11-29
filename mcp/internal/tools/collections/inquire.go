package collections

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"uuid"

	"github.com/coreofscience/go-bibx/mcp/internal/models"
	"github.com/coreofscience/go-bibx/services"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	// DefaultLimit is the default number of works to fetch if not specified.
	DefaultLimit = 200

	// DefaultInquireWaitTimeout is how long inquire waits for a newly started
	// job to complete before returning status "pending" or "running".
	DefaultInquireWaitTimeout = 10 * time.Second
)

// InquireInput represents the input parameters for the Inquire tool.
type InquireInput struct {
	// Query is the search query for the collection.
	Query string `json:"query" jsonschema:"A single research concept of 1-3 words, e.g. 'stream processing'. Every term must appear in a work's title or abstract, so long multi-concept queries return almost nothing; inquire separate concepts into separate collections instead."`
	// Limit is the number of initial results to fetch (default: 200, max: 1000).
	Limit int `json:"limit,omitempty" jsonschema:"Maximum number of initial seed works to fetch from OpenAlex (1-1000, default: 200). For best results, try between 200 and 500."`
	// Force forces re-fetching and recalculation of existing query results.
	Force bool `json:"force,omitempty" jsonschema:"Re-fetch from OpenAlex and recompute the citation graph even if a cached collection exists for this query and limit"`
	// Name is an optional name alias for the collection.
	Name string `json:"name,omitempty" jsonschema:"Optional human-readable alias for referencing this collection in other tools"`
	// ReturnImmediately bypasses the brief initial wait on a cache miss.
	ReturnImmediately bool `json:"return_immediately,omitempty" jsonschema:"Return immediately with a job_id on a cache miss instead of waiting briefly for completion"`
}

// InquireOutput contains the inquiry job status and, when completed, the
// collection details.
type InquireOutput struct {
	Status     string                    `json:"status" jsonschema:"Job status: pending, running, completed, or failed"`
	JobID      string                    `json:"job_id,omitempty" jsonschema:"Job UUID to pass to inquire_status when status is pending or running"`
	Stage      string                    `json:"stage,omitempty" jsonschema:"Current execution stage when the job is still in progress"`
	Collection *models.CollectionSummary `json:"collection,omitempty" jsonschema:"Metadata of the created or cached bibliographic collection (present when status is completed)"`
	IsNew      bool                      `json:"is_new,omitempty" jsonschema:"True if newly fetched and analyzed; false if an existing cached collection was returned"`
	Warnings   []string                  `json:"warnings,omitempty" jsonschema:"Problems with the result that may need a different query, such as far fewer matching works than requested"`
	Error      string                    `json:"error,omitempty" jsonschema:"Error message if the inquiry job failed"`
}

// lowSeedRatio is the fraction of the limit below which a newly fetched
// collection is reported as suspiciously small.
const lowSeedRatio = 0.5

// seedFilters describes the fixed OpenAlex filters applied by inquire.
const seedFilters = "works that have an abstract, at least one reference and more than one citation"

// inquireDescription tells the agent how queries are matched and what gets fetched.
const inquireDescription = "Fetch the OpenAlex works most relevant to a research topic, add the works they cite, " +
	"run Tree of Science (SAP) network analysis, and store the collection. " +
	"The query is matched against titles and abstracts and every term must match, so use one concept of 1-3 words per call. " +
	"Only " + seedFilters + " are fetched directly, whatever their type (journal articles, conference papers, reviews and so on). " +
	"Works without references, such as many books, enter the collection only when a fetched work cites them. " +
	"Results for the same query and limit are cached; pass force to re-fetch. " +
	"Uncached inquiries may run asynchronously and return status 'pending' or 'running' with a job_id; " +
	"poll inquire_status with that job_id until status is 'completed' or 'failed'."

// Inquire holds the inquire tool.
type Inquire struct {
	jobs        services.InquireJobService
	waitTimeout time.Duration
}

// NewInquire creates an [Inquire] instance backed by the given [services.InquireJobService].
func NewInquire(jobs services.InquireJobService, waitTimeout time.Duration) *Inquire {
	return &Inquire{
		jobs:        jobs,
		waitTimeout: waitTimeout,
	}
}

// Tool creates the [mcp.Tool] definition for the [Inquire] tool.
func (i *Inquire) Tool() *mcp.Tool {
	return &mcp.Tool{
		Annotations: &mcp.ToolAnnotations{
			DestructiveHint: new(false),
			IdempotentHint:  true,
			OpenWorldHint:   new(true),
			ReadOnlyHint:    false,
			Title:           "map a research topic",
		},
		Description: inquireDescription,
		Name:        "inquire",
		Title:       "Map a research topic",
	}
}

// Handle handles the incoming tool call requests.
func (i *Inquire) Handle(
	ctx context.Context,
	request *mcp.CallToolRequest,
	input *InquireInput,
) (*mcp.CallToolResult, *InquireOutput, error) {
	if input == nil {
		return nil, nil, errors.New("query is required")
	}

	query := strings.TrimSpace(input.Query)
	if query == "" {
		return nil, nil, errors.New("query is required")
	}

	limit := DefaultLimit
	if input.Limit != 0 {
		if input.Limit < 0 {
			return nil, nil, errors.New("limit must be greater than 0")
		}
		if input.Limit > 1000 {
			return nil, nil, errors.New("limit must be less than or equal to 1000")
		}
		limit = input.Limit
	}

	job, err := i.jobs.Start(ctx, query, limit, services.InquireOptions{
		Force: input.Force,
		Name:  input.Name,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("failed to inquire collection: %w", err)
	}

	if !job.Status.IsTerminal() && !input.ReturnImmediately && i.waitTimeout > 0 {
		job, err = i.jobs.Wait(ctx, job.ID, i.waitTimeout)
		if err != nil {
			return nil, nil, fmt.Errorf("failed to wait for inquiry job: %w", err)
		}
	}

	return inquireToolResult(job)
}

// inquireToolResult converts a [services.InquireJob] into an MCP tool result.
func inquireToolResult(job *services.InquireJob) (*mcp.CallToolResult, *InquireOutput, error) {
	out := &InquireOutput{
		Status: string(job.Status),
		IsNew:  job.IsNew,
		Error:  job.Error,
	}
	if job.ID != uuid.Nil() {
		out.JobID = job.ID.String()
	}
	if !job.Status.IsTerminal() && job.Stage != "" {
		out.Stage = string(job.Stage)
	}
	if job.Collection != nil {
		out.Collection = models.NewCollectionSummaryFromModel(job.Collection)
	}
	if job.Status == services.JobStatusCompleted {
		out.Warnings = inquireWarnings(job)
	}
	if job.Status == services.JobStatusFailed {
		if out.Error == "" {
			out.Error = "inquiry job failed"
		}
		return &mcp.CallToolResult{IsError: true}, out, nil
	}
	return &mcp.CallToolResult{IsError: false}, out, nil
}

// inquireWarnings explains a newly fetched collection that is much smaller than requested.
func inquireWarnings(job *services.InquireJob) []string {
	if !job.IsNew || job.ResultLimit <= 0 || float64(job.SeedCount) >= float64(job.ResultLimit)*lowSeedRatio {
		return nil
	}
	return []string{fmt.Sprintf(
		"OpenAlex returned only %d of the %d requested works. Every query term must appear in the title or abstract, "+
			"and only %s are fetched. Try a shorter query with a single concept.",
		job.SeedCount, job.ResultLimit, seedFilters,
	)}
}

// Register registers the current tool to the given [mcp.Server].
func (i *Inquire) Register(server *mcp.Server) {
	mcp.AddTool(server, i.Tool(), i.Handle)
}
