package collections

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"uuid"

	"github.com/coreofscience/go-bibx/services"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	// DefaultStatusWaitSeconds is the default wait duration for inquire_status.
	DefaultStatusWaitSeconds = 10

	// MaxStatusWaitSeconds is the maximum allowed wait_seconds for inquire_status.
	MaxStatusWaitSeconds = 15
)

// InquireStatusInput represents the input parameters for the inquire_status tool.
type InquireStatusInput struct {
	// JobID is the UUID of the inquiry job returned by inquire.
	JobID string `json:"job_id" jsonschema:"Job UUID returned by inquire"`
	// WaitSeconds is the optional seconds to wait for completion before returning (0-15, default: 10).
	WaitSeconds *int `json:"wait_seconds,omitempty" jsonschema:"Optional seconds to wait for completion before returning (0-15, default: 10; pass 0 to check immediately)"`
}

// InquireStatus holds the inquire_status tool.
type InquireStatus struct {
	jobs services.InquireJobService
}

// NewInquireStatus creates an [InquireStatus] instance.
func NewInquireStatus(jobs services.InquireJobService) *InquireStatus {
	return &InquireStatus{
		jobs: jobs,
	}
}

// Tool creates the [mcp.Tool] definition for the [InquireStatus] tool.
func (s *InquireStatus) Tool() *mcp.Tool {
	return &mcp.Tool{
		Annotations: &mcp.ToolAnnotations{
			DestructiveHint: new(false),
			IdempotentHint:  true,
			OpenWorldHint:   new(false),
			ReadOnlyHint:    true,
			Title:           "check inquiry job status",
		},
		Description: "Check the status of an asynchronous inquire job by job_id. " +
			"Optionally waits up to wait_seconds (0-15, default: 10; pass 0 to check immediately) " +
			"for the job to complete before returning its status, execution stage, or completed collection.",
		Name:  "inquire_status",
		Title: "Check inquiry job status",
	}
}

// Handle handles the incoming tool call requests.
func (s *InquireStatus) Handle(
	ctx context.Context,
	request *mcp.CallToolRequest,
	input *InquireStatusInput,
) (*mcp.CallToolResult, *InquireOutput, error) {
	if input == nil {
		return nil, nil, errors.New("job_id is required")
	}

	rawID := strings.TrimSpace(input.JobID)
	if rawID == "" {
		return nil, nil, errors.New("job_id is required")
	}

	id, err := uuid.Parse(rawID)
	if err != nil {
		return nil, nil, fmt.Errorf("invalid job_id %q: %w", rawID, err)
	}

	waitSeconds := DefaultStatusWaitSeconds
	if input.WaitSeconds != nil {
		if *input.WaitSeconds < 0 || *input.WaitSeconds > MaxStatusWaitSeconds {
			return nil, nil, fmt.Errorf("wait_seconds must be between 0 and %d", MaxStatusWaitSeconds)
		}
		waitSeconds = *input.WaitSeconds
	}

	var job *services.InquireJob
	if waitSeconds == 0 {
		job, err = s.jobs.Get(ctx, id)
	} else {
		job, err = s.jobs.Wait(ctx, id, time.Duration(waitSeconds)*time.Second)
	}
	if err != nil {
		if errors.Is(err, services.ErrJobNotFound) {
			return nil, nil, fmt.Errorf("inquire job not found: %s", id)
		}
		return nil, nil, fmt.Errorf("failed to get inquiry job status: %w", err)
	}

	return inquireToolResult(job)
}

// Register registers the current tool to the given [mcp.Server].
func (s *InquireStatus) Register(server *mcp.Server) {
	mcp.AddTool(server, s.Tool(), s.Handle)
}
