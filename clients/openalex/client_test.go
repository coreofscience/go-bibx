package openalex_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coreofscience/go-bibx/clients/openalex"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"resty.dev/v3"
)

func TestListWorksByIDs(t *testing.T) {
	t.Run("empty ids", func(t *testing.T) {
		client := openalex.NewRestyClient()
		works, err := client.ListWorksByIDs(context.Background(), []string{})
		assert.NoError(t, err)
		assert.Empty(t, works)
	})

	t.Run("successful fetch", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			filter := r.URL.Query().Get("filter")
			assert.Contains(t, filter, "ids.openalex:W1|W2")

			resp := openalex.WorksResponse{
				Works: []*openalex.Work{
					{ID: "W1", Title: new("Title 1")},
					{ID: "W2", Title: new("Title 2")},
				},
			}
			w.Header().Set("Content-Type", "application/json")
			err := json.NewEncoder(w).Encode(resp)
			require.NoError(t, err)
		}))
		defer server.Close()

		client := openalex.NewRestyClient(openalex.WithBaseURL(server.URL))
		works, err := client.ListWorksByIDs(context.Background(), []string{"W1", "W2"})

		assert.NoError(t, err)
		if assert.Len(t, works, 2) {
			assert.Equal(t, "W1", works[0].ID)
			assert.Equal(t, "W2", works[1].ID)
		}
	})

	t.Run("server error", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer server.Close()

		client := openalex.NewRestyClient(
			openalex.WithBaseURL(server.URL),
			openalex.WithHTTPClient(resty.New()), // Disable retries
		)
		_, err := client.ListWorksByIDs(context.Background(), []string{"W1"})

		assert.Error(t, err)
		assert.Contains(t, err.Error(), "500 Internal Server Error")
	})

	t.Run("multiple chunks", func(t *testing.T) {
		// MaxIdsPerRequest is 80, so 85 ids should result in 2 chunks
		ids := make([]string, 85)
		for i := range 85 {
			ids[i] = fmt.Sprintf("W%d", i)
		}

		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			filter := r.URL.Query().Get("filter")
			// Each chunk should be handled
			w.Header().Set("Content-Type", "application/json")
			if strings.Contains(filter, "W0") {
				resp := openalex.WorksResponse{Works: make([]*openalex.Work, 80)}
				err := json.NewEncoder(w).Encode(resp)
				require.NoError(t, err)
			} else {
				resp := openalex.WorksResponse{Works: make([]*openalex.Work, 5)}
				err := json.NewEncoder(w).Encode(resp)
				require.NoError(t, err)
			}
		}))
		defer server.Close()

		client := openalex.NewRestyClient(openalex.WithBaseURL(server.URL))
		works, err := client.ListWorksByIDs(context.Background(), ids)

		assert.NoError(t, err)
		assert.Len(t, works, 85)
	})
}

func TestSearchWorks(t *testing.T) {
	t.Run("successful fetch with pagination", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			page := r.URL.Query().Get("page")
			resp := openalex.WorksResponse{
				Works: []*openalex.Work{
					{ID: fmt.Sprintf("W-%s", page), Title: new(fmt.Sprintf("Title %s", page))},
				},
			}
			w.Header().Set("Content-Type", "application/json")
			err := json.NewEncoder(w).Encode(resp)
			require.NoError(t, err)
		}))
		defer server.Close()

		client := openalex.NewRestyClient(openalex.WithBaseURL(server.URL))
		// MaxWorksPerPage is 200, so limit 250 should request 2 pages
		works, err := client.SearchWorks(context.Background(), "test query", 250)

		assert.NoError(t, err)
		// Since our mock returns 1 work per page, we expect 2 works total
		assert.Len(t, works, 2)
	})

	t.Run("server error", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
		}))
		defer server.Close()

		client := openalex.NewRestyClient(
			openalex.WithBaseURL(server.URL),
			openalex.WithHTTPClient(resty.New()), // Disable retries
		)
		_, err := client.SearchWorks(context.Background(), "query", 10)

		assert.Error(t, err)
		assert.Contains(t, err.Error(), "503 Service Unavailable")
	})

	t.Run("preserves page order when later pages finish first and sanitizes filter delimiters", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			filter := r.URL.Query().Get("filter")
			assert.Contains(t, filter, "title_and_abstract.search:covid+19+review+study")
			assert.Contains(t, filter, "referenced_works_count:>0")
			assert.Contains(t, filter, "cited_by_count:>1")
			assert.Contains(t, filter, "has_abstract:true")
			assert.NotContains(t, filter, "type:")
			assert.Contains(t, strings.Split(r.URL.Query().Get("select"), ","), "type")
			assert.Equal(t, "relevance_score:desc", r.URL.Query().Get("sort"))

			page := r.URL.Query().Get("page")
			if page == "1" {
				// Delay page 1 so page 2 completes first
				time.Sleep(30 * time.Millisecond)
			}

			works := make([]*openalex.Work, openalex.MaxWorksPerPage)
			for i := range openalex.MaxWorksPerPage {
				works[i] = &openalex.Work{
					ID: fmt.Sprintf("W-p%s-%d", page, i),
				}
			}
			w.Header().Set("Content-Type", "application/json")
			err := json.NewEncoder(w).Encode(openalex.WorksResponse{Works: works})
			require.NoError(t, err)
		}))
		defer server.Close()

		client := openalex.NewRestyClient(openalex.WithBaseURL(server.URL))
		works, err := client.SearchWorks(context.Background(), "covid: 19, review study", 250)
		require.NoError(t, err)
		require.Len(t, works, 250)
		// First 200 items must be from page 1, next 50 from page 2
		assert.Equal(t, "W-p1-0", works[0].ID)
		assert.Equal(t, "W-p1-199", works[199].ID)
		assert.Equal(t, "W-p2-0", works[200].ID)
		assert.Equal(t, "W-p2-49", works[249].ID)
	})
}

func TestReferenceToWork_DoesNotShadowRichPermalink(t *testing.T) {
	stub := openalex.ReferenceToWork("https://openalex.org/W999")
	assert.Nil(t, stub.Permalink)

	landingURL := "https://publisher.example.com/paper"
	rich := openalex.ToWork(&openalex.Work{
		ID:  "https://openalex.org/W999",
		IDs: openalex.WorkIDs{OpenAlex: "https://openalex.org/W999"},
		PrimaryLocation: &openalex.WorkLocation{
			LandingPageURL: &landingURL,
		},
	})

	merged := stub.Merge(rich)
	require.NotNil(t, merged.Permalink)
	assert.Equal(t, landingURL, *merged.Permalink)
}

func TestToWork_Types(t *testing.T) {
	t.Run("keeps the work and venue types", func(t *testing.T) {
		work := openalex.ToWork(&openalex.Work{
			ID:   "https://openalex.org/W1",
			Type: "conference-paper",
			PrimaryLocation: &openalex.WorkLocation{
				Source: &openalex.WorkLocationSource{DisplayName: "SOSP", Type: "conference"},
			},
		})
		assert.Equal(t, new("conference-paper"), work.Type)
		assert.Equal(t, new("conference"), work.VenueType)
	})

	t.Run("leaves unknown types empty", func(t *testing.T) {
		work := openalex.ToWork(&openalex.Work{ID: "https://openalex.org/W1"})
		assert.Nil(t, work.Type)
		assert.Nil(t, work.VenueType)
	})
}

func TestToWork_Venue(t *testing.T) {
	repository := &openalex.WorkLocationSource{DisplayName: "KTH DiVA", Type: "repository"}
	journal := &openalex.WorkLocationSource{
		DisplayName:          "IEEE Data Engineering Bulletin",
		Type:                 "journal",
		HostOrganizationName: new("IEEE"),
	}
	conference := &openalex.WorkLocationSource{DisplayName: "SOSP", Type: "conference"}
	series := &openalex.WorkLocationSource{DisplayName: "LNCS", Type: "book series", HostOrganizationName: new("Springer")}

	tests := []struct {
		name          string
		primary       *openalex.WorkLocationSource
		locations     []*openalex.WorkLocationSource
		wantVenue     *string
		wantType      *string
		wantPublisher *string
	}{
		{
			name:          "repository copy uses the journal from another location",
			primary:       repository,
			locations:     []*openalex.WorkLocationSource{repository, nil, journal},
			wantVenue:     new("IEEE Data Engineering Bulletin"),
			wantType:      new("journal"),
			wantPublisher: new("IEEE"),
		},
		{
			name:      "repository copy uses the conference from another location",
			primary:   repository,
			locations: []*openalex.WorkLocationSource{conference},
			wantVenue: new("SOSP"),
			wantType:  new("conference"),
		},
		{
			name:      "repository copy without another venue stays",
			primary:   repository,
			locations: []*openalex.WorkLocationSource{repository, series},
			wantVenue: new("KTH DiVA"),
			wantType:  new("repository"),
		},
		{
			name:          "missing primary source uses a journal location",
			locations:     []*openalex.WorkLocationSource{journal},
			wantVenue:     new("IEEE Data Engineering Bulletin"),
			wantType:      new("journal"),
			wantPublisher: new("IEEE"),
		},
		{
			name:          "other primary sources are kept",
			primary:       series,
			locations:     []*openalex.WorkLocationSource{journal},
			wantVenue:     new("LNCS"),
			wantType:      new("book series"),
			wantPublisher: new("Springer"),
		},
		{
			name: "no sources",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			raw := &openalex.Work{
				ID:              "https://openalex.org/W1",
				PrimaryLocation: &openalex.WorkLocation{Source: tt.primary},
			}
			for _, source := range tt.locations {
				raw.Locations = append(raw.Locations, openalex.WorkLocation{Source: source})
			}
			work := openalex.ToWork(raw)
			assert.Equal(t, tt.wantVenue, work.Venue)
			assert.Equal(t, tt.wantType, work.VenueType)
			assert.Equal(t, tt.wantPublisher, work.Publisher)
		})
	}
}

func TestToWork_Institution(t *testing.T) {
	t.Run("uses the first institution listed for the authors", func(t *testing.T) {
		work := openalex.ToWork(&openalex.Work{
			ID: "https://openalex.org/W1",
			Authorships: []openalex.WorkAuthorship{
				{Author: openalex.Author{DisplayName: "No Affiliation"}},
				{
					Author:       openalex.Author{DisplayName: "Peter Mell"},
					Institutions: []openalex.WorkInstitution{{DisplayName: "NIST"}, {DisplayName: "Other"}},
				},
			},
		})
		assert.Equal(t, new("NIST"), work.Institution)
	})

	t.Run("leaves it empty when no author has one", func(t *testing.T) {
		work := openalex.ToWork(&openalex.Work{ID: "https://openalex.org/W1"})
		assert.Nil(t, work.Institution)
	})
}

func TestToWork_PageRange(t *testing.T) {
	tests := []struct {
		name  string
		first *string
		last  *string
		want  *string
	}{
		{name: "first and last", first: new("107"), last: new("113"), want: new("107-113")},
		{name: "first only", first: new("107"), want: new("107")},
		{name: "same first and last", first: new("42"), last: new("42"), want: new("42")},
		{name: "empty last", first: new("107"), last: new(""), want: new("107")},
		{name: "no pages"},
		{name: "last only", last: new("113")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			work := openalex.ToWork(&openalex.Work{
				ID:     "https://openalex.org/W1",
				Biblio: openalex.WorkBiblio{FirstPage: tt.first, LastPage: tt.last},
			})
			assert.Equal(t, tt.want, work.Page)
		})
	}
}

func TestToWork_IDs(t *testing.T) {
	work := openalex.ToWork(&openalex.Work{
		ID: "https://openalex.org/W1",
		IDs: openalex.WorkIDs{
			OpenAlex: "https://openalex.org/W1",
			DOI:      "https://doi.org/10.1000/xyz123",
			MAG:      "123456789",
			PMID:     "https://pubmed.ncbi.nlm.nih.gov/12345",
			PMCID:    "https://www.ncbi.nlm.nih.gov/pmc/articles/PMC12345",
			Arxiv:    "2301.00001",
			ISBN:     []string{"978-0-12-345678-9", "978-0-98-765432-1"},
		},
	})

	assert.ElementsMatch(t, []string{
		"openalex:https://openalex.org/W1",
		"doi:10.1000/xyz123",
		"mag:123456789",
		"pmid:https://pubmed.ncbi.nlm.nih.gov/12345",
		"pmcid:https://www.ncbi.nlm.nih.gov/pmc/articles/PMC12345",
		"arxiv:2301.00001",
		"isbn:978-0-12-345678-9",
		"isbn:978-0-98-765432-1",
	}, work.IDs.Items())
}
