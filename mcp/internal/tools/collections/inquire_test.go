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

func TestInquireTool(t *testing.T) {
	mockJobSvc := servicesmocks.NewMockInquireJobService(t)
	server := mcp.NewServer(&mcp.Implementation{Name: "test-server", Version: "0.1.0"}, nil)

	const waitTimeout = 10 * time.Second
	inquireTool := collections.NewInquire(mockJobSvc, waitTimeout)
	inquireTool.Register(server)

	client := mcptest.Connect(t, server)

	colID := uuid.NewV7()
	testCol := &services.Collection{
		ID:          colID,
		Query:       "graph algorithms",
		ResultLimit: 200,
		WorkCount:   30,
		CreatedAt:   time.Now().UTC(),
		UpdatedAt:   time.Now().UTC(),
	}

	t.Run("lists tool metadata", func(t *testing.T) {
		res, err := client.ListTools(t.Context(), nil)
		require.NoError(t, err)
		require.NotNil(t, res)
		require.Len(t, res.Tools, 1)
		assert.Equal(t, "inquire", res.Tools[0].Name)
		assert.Equal(t, "Map a research topic", res.Tools[0].Title)
		assert.True(t, *res.Tools[0].Annotations.OpenWorldHint)
		mcptest.AssertPropertyDescriptions(t, res.Tools[0].InputSchema, "query", "limit", "force", "name", "return_immediately")
		mcptest.AssertPropertyDescriptions(t, res.Tools[0].OutputSchema, "status", "job_id", "stage", "collection", "is_new", "warnings", "error")
	})

	t.Run("cached collection completes immediately without waiting", func(t *testing.T) {
		mockJobSvc.EXPECT().
			Start(mock.Anything, "cached topic", 200, services.InquireOptions{}).
			Return(&services.InquireJob{
				Query:        "cached topic",
				ResultLimit:  200,
				Status:       services.JobStatusCompleted,
				Stage:        services.StageDone,
				CollectionID: &colID,
				Collection:   testCol,
				IsNew:        false,
			}, nil).
			Once()

		res, err := client.CallTool(t.Context(), &mcp.CallToolParams{
			Name: "inquire",
			Arguments: map[string]any{
				"query": "cached topic",
			},
		})
		require.NoError(t, err)
		assert.False(t, res.IsError)

		var out collections.InquireOutput
		err = json.Unmarshal([]byte(res.Content[0].(*mcp.TextContent).Text), &out)
		require.NoError(t, err)
		assert.Equal(t, "completed", out.Status)
		assert.Empty(t, out.JobID)
		assert.Empty(t, out.Stage)
		assert.False(t, out.IsNew)
		require.NotNil(t, out.Collection)
		assert.Equal(t, colID.String(), out.Collection.ID)
		assert.Empty(t, out.Warnings)
	})

	t.Run("async job completing within wait timeout", func(t *testing.T) {
		jobID := uuid.NewV7()
		mockJobSvc.EXPECT().
			Start(mock.Anything, "graph algorithms", 200, services.InquireOptions{Name: "graphs"}).
			Return(&services.InquireJob{
				ID:          jobID,
				Query:       "graph algorithms",
				ResultLimit: 200,
				Status:      services.JobStatusPending,
				Stage:       services.StageQueued,
			}, nil).
			Once()
		mockJobSvc.EXPECT().
			Wait(mock.Anything, jobID, waitTimeout).
			Return(&services.InquireJob{
				ID:           jobID,
				Query:        "graph algorithms",
				ResultLimit:  200,
				Status:       services.JobStatusCompleted,
				Stage:        services.StageDone,
				CollectionID: &colID,
				Collection:   testCol,
				IsNew:        true,
				SeedCount:    200,
			}, nil).
			Once()

		res, err := client.CallTool(t.Context(), &mcp.CallToolParams{
			Name: "inquire",
			Arguments: map[string]any{
				"query": "graph algorithms",
				"name":  "graphs",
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
		assert.Equal(t, "graph algorithms", out.Collection.Query)
		assert.Empty(t, out.Warnings)
	})

	t.Run("still running after wait timeout returns running and job_id", func(t *testing.T) {
		jobID := uuid.NewV7()
		mockJobSvc.EXPECT().
			Start(mock.Anything, "distributed consensus", 300, services.InquireOptions{Force: true}).
			Return(&services.InquireJob{
				ID:          jobID,
				Query:       "distributed consensus",
				ResultLimit: 300,
				Status:      services.JobStatusPending,
				Stage:       services.StageQueued,
			}, nil).
			Once()
		mockJobSvc.EXPECT().
			Wait(mock.Anything, jobID, waitTimeout).
			Return(&services.InquireJob{
				ID:          jobID,
				Query:       "distributed consensus",
				ResultLimit: 300,
				Status:      services.JobStatusRunning,
				Stage:       services.StageEnriching,
			}, nil).
			Once()

		res, err := client.CallTool(t.Context(), &mcp.CallToolParams{
			Name: "inquire",
			Arguments: map[string]any{
				"query": "distributed consensus",
				"limit": 300,
				"force": true,
			},
		})
		require.NoError(t, err)
		assert.False(t, res.IsError)

		var out collections.InquireOutput
		err = json.Unmarshal([]byte(res.Content[0].(*mcp.TextContent).Text), &out)
		require.NoError(t, err)
		assert.Equal(t, "running", out.Status)
		assert.Equal(t, jobID.String(), out.JobID)
		assert.Equal(t, "enriching", out.Stage)
		assert.Nil(t, out.Collection)
		assert.Empty(t, out.Warnings)
	})

	t.Run("return_immediately skips wait", func(t *testing.T) {
		jobID := uuid.NewV7()
		mockJobSvc.EXPECT().
			Start(mock.Anything, "stream processing", 200, services.InquireOptions{}).
			Return(&services.InquireJob{
				ID:          jobID,
				Query:       "stream processing",
				ResultLimit: 200,
				Status:      services.JobStatusPending,
				Stage:       services.StageQueued,
			}, nil).
			Once()

		res, err := client.CallTool(t.Context(), &mcp.CallToolParams{
			Name: "inquire",
			Arguments: map[string]any{
				"query":              "stream processing",
				"return_immediately": true,
			},
		})
		require.NoError(t, err)
		assert.False(t, res.IsError)

		var out collections.InquireOutput
		err = json.Unmarshal([]byte(res.Content[0].(*mcp.TextContent).Text), &out)
		require.NoError(t, err)
		assert.Equal(t, "pending", out.Status)
		assert.Equal(t, jobID.String(), out.JobID)
		assert.Equal(t, "queued", out.Stage)
		assert.Nil(t, out.Collection)
	})

	t.Run("few matching works returns a warning", func(t *testing.T) {
		jobID := uuid.NewV7()
		mockJobSvc.EXPECT().
			Start(mock.Anything, "nosql cap theorem consistency", 200, services.InquireOptions{}).
			Return(&services.InquireJob{
				ID:          jobID,
				Query:       "nosql cap theorem consistency",
				ResultLimit: 200,
				Status:      services.JobStatusPending,
				Stage:       services.StageQueued,
			}, nil).
			Once()
		mockJobSvc.EXPECT().
			Wait(mock.Anything, jobID, waitTimeout).
			Return(&services.InquireJob{
				ID:           jobID,
				Query:        "nosql cap theorem consistency",
				ResultLimit:  200,
				Status:       services.JobStatusCompleted,
				Stage:        services.StageDone,
				CollectionID: &colID,
				Collection:   testCol,
				IsNew:        true,
				SeedCount:    1,
			}, nil).
			Once()

		res, err := client.CallTool(t.Context(), &mcp.CallToolParams{
			Name: "inquire",
			Arguments: map[string]any{
				"query": "nosql cap theorem consistency",
			},
		})
		require.NoError(t, err)
		assert.False(t, res.IsError)

		var out collections.InquireOutput
		err = json.Unmarshal([]byte(res.Content[0].(*mcp.TextContent).Text), &out)
		require.NoError(t, err)
		assert.Equal(t, "completed", out.Status)
		require.Len(t, out.Warnings, 1)
		assert.Contains(t, out.Warnings[0], "only 1 of the 200 requested works")
	})

	t.Run("failed job returns tool error with failure details", func(t *testing.T) {
		jobID := uuid.NewV7()
		mockJobSvc.EXPECT().
			Start(mock.Anything, "failing topic", 200, services.InquireOptions{}).
			Return(&services.InquireJob{
				ID:          jobID,
				Query:       "failing topic",
				ResultLimit: 200,
				Status:      services.JobStatusPending,
				Stage:       services.StageQueued,
			}, nil).
			Once()
		mockJobSvc.EXPECT().
			Wait(mock.Anything, jobID, waitTimeout).
			Return(&services.InquireJob{
				ID:          jobID,
				Query:       "failing topic",
				ResultLimit: 200,
				Status:      services.JobStatusFailed,
				Stage:       services.StageFetchingSeeds,
				Error:       "upstream API error",
			}, nil).
			Once()

		res, err := client.CallTool(t.Context(), &mcp.CallToolParams{
			Name: "inquire",
			Arguments: map[string]any{
				"query": "failing topic",
			},
		})
		require.NoError(t, err)
		assert.True(t, res.IsError)

		var out collections.InquireOutput
		err = json.Unmarshal([]byte(res.Content[0].(*mcp.TextContent).Text), &out)
		require.NoError(t, err)
		assert.Equal(t, "failed", out.Status)
		assert.Equal(t, jobID.String(), out.JobID)
		assert.Equal(t, "upstream API error", out.Error)
	})

	t.Run("missing query returns error", func(t *testing.T) {
		res, err := client.CallTool(t.Context(), &mcp.CallToolParams{
			Name: "inquire",
			Arguments: map[string]any{
				"query": "   ",
			},
		})
		require.NoError(t, err)
		assert.True(t, res.IsError)
		assert.Contains(t, res.Content[0].(*mcp.TextContent).Text, "query is required")
	})

	t.Run("limit out of bounds returns error", func(t *testing.T) {
		res, err := client.CallTool(t.Context(), &mcp.CallToolParams{
			Name: "inquire",
			Arguments: map[string]any{
				"query": "graph algorithms",
				"limit": 1001,
			},
		})
		require.NoError(t, err)
		assert.True(t, res.IsError)
		assert.Contains(t, res.Content[0].(*mcp.TextContent).Text, "limit must be less than or equal to 1000")

		resNeg, err := client.CallTool(t.Context(), &mcp.CallToolParams{
			Name: "inquire",
			Arguments: map[string]any{
				"query": "graph algorithms",
				"limit": -1,
			},
		})
		require.NoError(t, err)
		assert.True(t, resNeg.IsError)
		assert.Contains(t, resNeg.Content[0].(*mcp.TextContent).Text, "limit must be greater than 0")
	})

	t.Run("start service failure returns error", func(t *testing.T) {
		mockJobSvc.EXPECT().
			Start(mock.Anything, "conflict topic", 200, services.InquireOptions{Name: "taken"}).
			Return(nil, services.ErrCollectionExists).
			Once()

		res, err := client.CallTool(t.Context(), &mcp.CallToolParams{
			Name: "inquire",
			Arguments: map[string]any{
				"query": "conflict topic",
				"name":  "taken",
			},
		})
		require.NoError(t, err)
		assert.True(t, res.IsError)
		assert.Contains(t, res.Content[0].(*mcp.TextContent).Text, services.ErrCollectionExists.Error())
	})

	t.Run("wait service failure returns error", func(t *testing.T) {
		jobID := uuid.NewV7()
		mockJobSvc.EXPECT().
			Start(mock.Anything, "wait error topic", 200, services.InquireOptions{}).
			Return(&services.InquireJob{
				ID:          jobID,
				Query:       "wait error topic",
				ResultLimit: 200,
				Status:      services.JobStatusPending,
				Stage:       services.StageQueued,
			}, nil).
			Once()
		mockJobSvc.EXPECT().
			Wait(mock.Anything, jobID, waitTimeout).
			Return(nil, errors.New("db closed")).
			Once()

		res, err := client.CallTool(t.Context(), &mcp.CallToolParams{
			Name: "inquire",
			Arguments: map[string]any{
				"query": "wait error topic",
			},
		})
		require.NoError(t, err)
		assert.True(t, res.IsError)
		assert.Contains(t, res.Content[0].(*mcp.TextContent).Text, "db closed")
	})

	t.Run("zero wait timeout skips wait", func(t *testing.T) {
		noWaitMock := servicesmocks.NewMockInquireJobService(t)
		noWaitServer := mcp.NewServer(&mcp.Implementation{Name: "test-server", Version: "0.1.0"}, nil)
		collections.NewInquire(noWaitMock, 0).Register(noWaitServer)
		noWaitClient := mcptest.Connect(t, noWaitServer)

		jobID := uuid.NewV7()
		noWaitMock.EXPECT().
			Start(mock.Anything, "fast return", 200, services.InquireOptions{}).
			Return(&services.InquireJob{
				ID:          jobID,
				Query:       "fast return",
				ResultLimit: 200,
				Status:      services.JobStatusPending,
				Stage:       services.StageQueued,
			}, nil).
			Once()

		res, err := noWaitClient.CallTool(t.Context(), &mcp.CallToolParams{
			Name: "inquire",
			Arguments: map[string]any{
				"query": "fast return",
			},
		})
		require.NoError(t, err)
		assert.False(t, res.IsError)

		var out collections.InquireOutput
		err = json.Unmarshal([]byte(res.Content[0].(*mcp.TextContent).Text), &out)
		require.NoError(t, err)
		assert.Equal(t, "pending", out.Status)
		assert.Equal(t, jobID.String(), out.JobID)
	})
}
