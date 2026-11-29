package collections_test

import (
	"encoding/json"
	"errors"
	"testing"
	"time"
	"uuid"

	servicesmocks "github.com/coreofscience/go-bibx/internal/mocks/services"
	mcptest "github.com/coreofscience/go-bibx/mcp/internal/test"
	"github.com/coreofscience/go-bibx/mcp/internal/tools/collections"
	"github.com/coreofscience/go-bibx/services"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestInquireStatusTool(t *testing.T) {
	mockJobSvc := servicesmocks.NewMockInquireJobService(t)
	server := mcp.NewServer(&mcp.Implementation{Name: "test-server", Version: "0.1.0"}, nil)

	statusTool := collections.NewInquireStatus(mockJobSvc)
	statusTool.Register(server)

	client := mcptest.Connect(t, server)

	colID := uuid.NewV7()
	testCol := &services.Collection{
		ID:          colID,
		Query:       "graph algorithms",
		ResultLimit: 200,
		WorkCount:   42,
		CreatedAt:   time.Now().UTC(),
		UpdatedAt:   time.Now().UTC(),
	}

	t.Run("lists tool metadata", func(t *testing.T) {
		res, err := client.ListTools(t.Context(), nil)
		require.NoError(t, err)
		require.NotNil(t, res)
		require.Len(t, res.Tools, 1)
		tool := res.Tools[0]
		assert.Equal(t, "inquire_status", tool.Name)
		assert.Equal(t, "Check inquiry job status", tool.Title)
		assert.True(t, tool.Annotations.ReadOnlyHint)
		assert.True(t, tool.Annotations.IdempotentHint)
		assert.False(t, *tool.Annotations.DestructiveHint)
		assert.False(t, *tool.Annotations.OpenWorldHint)
		mcptest.AssertPropertyDescriptions(t, tool.InputSchema, "job_id", "wait_seconds")
		mcptest.AssertPropertyDescriptions(t, tool.OutputSchema, "status", "job_id", "stage", "collection", "is_new", "warnings", "error")
	})

	t.Run("polls to completion with default wait and surfaces warnings", func(t *testing.T) {
		jobID := uuid.NewV7()
		mockJobSvc.EXPECT().
			Wait(mock.Anything, jobID, 10*time.Second).
			Return(&services.InquireJob{
				ID:           jobID,
				Query:        "narrow topic",
				ResultLimit:  200,
				Status:       services.JobStatusCompleted,
				Stage:        services.StageDone,
				CollectionID: &colID,
				Collection:   testCol,
				IsNew:        true,
				SeedCount:    5,
			}, nil).
			Once()

		res, err := client.CallTool(t.Context(), &mcp.CallToolParams{
			Name: "inquire_status",
			Arguments: map[string]any{
				"job_id": jobID.String(),
			},
		})
		require.NoError(t, err)
		assert.False(t, res.IsError)

		var out collections.InquireOutput
		err = json.Unmarshal([]byte(res.Content[0].(*mcp.TextContent).Text), &out)
		require.NoError(t, err)
		assert.Equal(t, "completed", out.Status)
		assert.Equal(t, jobID.String(), out.JobID)
		assert.Empty(t, out.Stage)
		assert.True(t, out.IsNew)
		require.NotNil(t, out.Collection)
		assert.Equal(t, colID.String(), out.Collection.ID)
		require.Len(t, out.Warnings, 1)
		assert.Contains(t, out.Warnings[0], "only 5 of the 200 requested works")
	})

	t.Run("respects custom wait_seconds while still running", func(t *testing.T) {
		jobID := uuid.NewV7()
		mockJobSvc.EXPECT().
			Wait(mock.Anything, jobID, 5*time.Second).
			Return(&services.InquireJob{
				ID:          jobID,
				Query:       "graph algorithms",
				ResultLimit: 200,
				Status:      services.JobStatusRunning,
				Stage:       services.StageScoring,
			}, nil).
			Once()

		res, err := client.CallTool(t.Context(), &mcp.CallToolParams{
			Name: "inquire_status",
			Arguments: map[string]any{
				"job_id":       jobID.String(),
				"wait_seconds": 5,
			},
		})
		require.NoError(t, err)
		assert.False(t, res.IsError)

		var out collections.InquireOutput
		err = json.Unmarshal([]byte(res.Content[0].(*mcp.TextContent).Text), &out)
		require.NoError(t, err)
		assert.Equal(t, "running", out.Status)
		assert.Equal(t, jobID.String(), out.JobID)
		assert.Equal(t, "scoring", out.Stage)
		assert.Nil(t, out.Collection)
	})

	t.Run("wait_seconds 0 checks immediately with Get", func(t *testing.T) {
		jobID := uuid.NewV7()
		mockJobSvc.EXPECT().
			Get(mock.Anything, jobID).
			Return(&services.InquireJob{
				ID:          jobID,
				Query:       "graph algorithms",
				ResultLimit: 200,
				Status:      services.JobStatusRunning,
				Stage:       services.StageFetchingSeeds,
			}, nil).
			Once()

		res, err := client.CallTool(t.Context(), &mcp.CallToolParams{
			Name: "inquire_status",
			Arguments: map[string]any{
				"job_id":       jobID.String(),
				"wait_seconds": 0,
			},
		})
		require.NoError(t, err)
		assert.False(t, res.IsError)

		var out collections.InquireOutput
		err = json.Unmarshal([]byte(res.Content[0].(*mcp.TextContent).Text), &out)
		require.NoError(t, err)
		assert.Equal(t, "running", out.Status)
		assert.Equal(t, "fetching_seeds", out.Stage)
	})

	t.Run("failed job returns tool error with failure details", func(t *testing.T) {
		jobID := uuid.NewV7()
		mockJobSvc.EXPECT().
			Wait(mock.Anything, jobID, 10*time.Second).
			Return(&services.InquireJob{
				ID:          jobID,
				Query:       "broken topic",
				ResultLimit: 200,
				Status:      services.JobStatusFailed,
				Error:       "openalex timeout",
			}, nil).
			Once()

		res, err := client.CallTool(t.Context(), &mcp.CallToolParams{
			Name: "inquire_status",
			Arguments: map[string]any{
				"job_id": jobID.String(),
			},
		})
		require.NoError(t, err)
		assert.True(t, res.IsError)

		var out collections.InquireOutput
		err = json.Unmarshal([]byte(res.Content[0].(*mcp.TextContent).Text), &out)
		require.NoError(t, err)
		assert.Equal(t, "failed", out.Status)
		assert.Equal(t, jobID.String(), out.JobID)
		assert.Equal(t, "openalex timeout", out.Error)
	})

	t.Run("invalid job_id returns error", func(t *testing.T) {
		res, err := client.CallTool(t.Context(), &mcp.CallToolParams{
			Name: "inquire_status",
			Arguments: map[string]any{
				"job_id": "not-a-uuid",
			},
		})
		require.NoError(t, err)
		assert.True(t, res.IsError)
		assert.Contains(t, res.Content[0].(*mcp.TextContent).Text, "invalid job_id")
	})

	t.Run("missing job_id returns error", func(t *testing.T) {
		res, err := client.CallTool(t.Context(), &mcp.CallToolParams{
			Name: "inquire_status",
			Arguments: map[string]any{
				"job_id": "   ",
			},
		})
		require.NoError(t, err)
		assert.True(t, res.IsError)
		assert.Contains(t, res.Content[0].(*mcp.TextContent).Text, "job_id is required")
	})

	t.Run("wait_seconds out of range returns error", func(t *testing.T) {
		jobID := uuid.NewV7()

		resNeg, err := client.CallTool(t.Context(), &mcp.CallToolParams{
			Name: "inquire_status",
			Arguments: map[string]any{
				"job_id":       jobID.String(),
				"wait_seconds": -1,
			},
		})
		require.NoError(t, err)
		assert.True(t, resNeg.IsError)
		assert.Contains(t, resNeg.Content[0].(*mcp.TextContent).Text, "wait_seconds must be between 0 and 15")

		resHigh, err := client.CallTool(t.Context(), &mcp.CallToolParams{
			Name: "inquire_status",
			Arguments: map[string]any{
				"job_id":       jobID.String(),
				"wait_seconds": 16,
			},
		})
		require.NoError(t, err)
		assert.True(t, resHigh.IsError)
		assert.Contains(t, resHigh.Content[0].(*mcp.TextContent).Text, "wait_seconds must be between 0 and 15")
	})

	t.Run("unknown job returns error", func(t *testing.T) {
		missingID := uuid.NewV7()
		mockJobSvc.EXPECT().
			Wait(mock.Anything, missingID, 10*time.Second).
			Return(nil, services.ErrJobNotFound).
			Once()

		res, err := client.CallTool(t.Context(), &mcp.CallToolParams{
			Name: "inquire_status",
			Arguments: map[string]any{
				"job_id": missingID.String(),
			},
		})
		require.NoError(t, err)
		assert.True(t, res.IsError)
		assert.Contains(t, res.Content[0].(*mcp.TextContent).Text, "inquire job not found")
	})

	t.Run("service failure returns error", func(t *testing.T) {
		jobID := uuid.NewV7()
		mockJobSvc.EXPECT().
			Get(mock.Anything, jobID).
			Return(nil, errors.New("database error")).
			Once()

		res, err := client.CallTool(t.Context(), &mcp.CallToolParams{
			Name: "inquire_status",
			Arguments: map[string]any{
				"job_id":       jobID.String(),
				"wait_seconds": 0,
			},
		})
		require.NoError(t, err)
		assert.True(t, res.IsError)
		assert.Contains(t, res.Content[0].(*mcp.TextContent).Text, "database error")
	})
}
