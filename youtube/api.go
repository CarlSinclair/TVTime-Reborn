package youtube

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	apiBase     = "https://www.googleapis.com/youtube/v3"
	maxAPIPages = 400
	feedSize    = 15
)

type API struct {
	key  string
	HTTP *http.Client
	Base string
}

func NewAPI(key string) *API {
	return &API{key: strings.TrimSpace(key), HTTP: &http.Client{Timeout: 20 * time.Second}, Base: apiBase}
}

type APIError struct {
	Status  int
	Reason  string
	Message string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("youtube api: status %d reason=%s: %s", e.Status, e.Reason, e.Message)
}

func IsAPIQuota(err error) bool {
	var e *APIError
	if !errors.As(err, &e) {
		return false
	}
	switch e.Reason {
	case "quotaExceeded", "rateLimitExceeded", "dailyLimitExceeded", "userRateLimitExceeded":
		return true
	}
	return false
}

type playlistItemsReply struct {
	NextPageToken string `json:"nextPageToken"`
	Items         []struct {
		Snippet struct {
			Title       string `json:"title"`
			Description string `json:"description"`
		} `json:"snippet"`
		ContentDetails struct {
			VideoID          string `json:"videoId"`
			VideoPublishedAt string `json:"videoPublishedAt"`
		} `json:"contentDetails"`
	} `json:"items"`
	Error *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Errors  []struct {
			Reason string `json:"reason"`
		} `json:"errors"`
	} `json:"error"`
}

// PlaylistVideos lists every video of a playlist with its exact publish time,
// 50 per request. Videos that are private or deleted come back without a date
// and are listed in the entries but absent from the dates map.
func (a *API) PlaylistVideos(ctx context.Context, playlistID string) ([]PlaylistEntry, map[string]time.Time, error) {
	if a.key == "" {
		return nil, nil, errors.New("youtube api: no key configured")
	}
	if !listIDRe.MatchString(playlistID) {
		return nil, nil, fmt.Errorf("youtube api: %q is not a playlist id", playlistID)
	}
	var entries []PlaylistEntry
	dates := map[string]time.Time{}
	token := ""
	for page := 0; page < maxAPIPages; page++ {
		r, err := a.playlistPage(ctx, playlistID, token, page+1, 50)
		if err != nil {
			return nil, nil, err
		}
		for _, it := range r.Items {
			id := it.ContentDetails.VideoID
			if !ValidVideoID(id) {
				continue
			}
			entries = append(entries, PlaylistEntry{ID: id, Title: it.Snippet.Title})
			if t, ok := parseStamp(it.ContentDetails.VideoPublishedAt); ok {
				dates[id] = t
			}
		}
		token = r.NextPageToken
		if token == "" {
			return entries, dates, nil
		}
	}
	return nil, nil, fmt.Errorf("youtube api playlist %s: more than %d pages", playlistID, maxAPIPages)
}

// Recent returns what Feed would for a channel or playlist, read through the
// Data API. The API does not give the source's title, so Title is empty. A
// channel costs one request; a playlist is read whole, because its owner may
// add new videos at either end, and its latest entries are kept.
func (a *API) Recent(ctx context.Context, sourceID string) (*Feed, error) {
	list, pages, size := sourceID, maxAPIPages, 50
	if !IsPlaylist(sourceID) {
		if list = UploadsPlaylist(sourceID); list == "" {
			return nil, fmt.Errorf("youtube api: invalid source id %q", sourceID)
		}
		pages, size = 1, feedSize
	}
	if a.key == "" {
		return nil, errors.New("youtube api: no key configured")
	}
	out := &Feed{SourceID: sourceID}
	token := ""
	for page := 0; page < pages; page++ {
		r, err := a.playlistPage(ctx, list, token, page+1, size)
		if err != nil {
			return nil, err
		}
		for _, it := range r.Items {
			t, ok := parseStamp(it.ContentDetails.VideoPublishedAt)
			if !ok || !ValidVideoID(it.ContentDetails.VideoID) {
				continue
			}
			out.Videos = append(out.Videos, Video{
				ID: it.ContentDetails.VideoID, Title: strings.TrimSpace(it.Snippet.Title),
				Description: strings.TrimSpace(it.Snippet.Description), Published: t.UTC(),
			})
		}
		if token = r.NextPageToken; token == "" {
			break
		}
	}
	if IsPlaylist(sourceID) && token != "" {
		return nil, fmt.Errorf("youtube api playlist %s: more than %d pages", list, maxAPIPages)
	}
	sort.SliceStable(out.Videos, func(i, j int) bool { return out.Videos[i].Published.After(out.Videos[j].Published) })
	if len(out.Videos) > feedSize {
		out.Videos = out.Videos[:feedSize]
	}
	return out, nil
}

func (a *API) playlistPage(ctx context.Context, playlistID, token string, page, size int) (*playlistItemsReply, error) {
	q := url.Values{"part": {"snippet,contentDetails"}, "maxResults": {strconv.Itoa(size)}, "playlistId": {playlistID}}
	if token != "" {
		q.Set("pageToken", token)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.Base+"/playlistItems?"+q.Encode(), nil)
	if err != nil {
		return nil, fmt.Errorf("youtube api playlist %s: %w", playlistID, err)
	}
	req.Header.Set("X-Goog-Api-Key", a.key)
	req.Header.Set("Accept", "application/json")
	resp, err := a.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("youtube api playlist %s page %d: %w", playlistID, page, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, fmt.Errorf("youtube api playlist %s page %d read: %w", playlistID, page, err)
	}
	var r playlistItemsReply
	jsonErr := json.Unmarshal(raw, &r)
	if resp.StatusCode != http.StatusOK {
		apiErr := &APIError{Status: resp.StatusCode, Message: "no error detail in the reply"}
		if jsonErr == nil && r.Error != nil {
			apiErr.Message = r.Error.Message
			if len(r.Error.Errors) > 0 {
				apiErr.Reason = r.Error.Errors[0].Reason
			}
		}
		return nil, fmt.Errorf("youtube api playlist %s page %d: %w", playlistID, page, apiErr)
	}
	if jsonErr != nil {
		return nil, fmt.Errorf("youtube api playlist %s page %d: bad reply: %w", playlistID, page, jsonErr)
	}
	return &r, nil
}
