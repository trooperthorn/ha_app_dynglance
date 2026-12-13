package dynglance

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func fetchTestFeed(t *testing.T, channelLink, thumbnail string, request rssFeedRequest) (rssFeedItem, string) {
	t.Helper()

	feed := `<?xml version="1.0"?>
<rss version="2.0" xmlns:media="http://search.yahoo.com/mrss/"><channel>
<title>Test</title>` + channelLink + `
<item><title>One</title><link>/post/1</link><media:thumbnail url="` + thumbnail + `"/></item>
</channel></rss>`

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(feed))
	}))
	t.Cleanup(srv.Close)

	widget := &rssWidget{cachedFeeds: make(map[string]*cachedRSSFeed)}
	request.URL = srv.URL + "/feed.xml"

	items, err := widget.fetchItemsFromFeedTask(request)
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("got %d items, want 1", len(items))
	}

	return items[0], srv.URL
}

func TestRSSRelativeURLsWithRootChannelLink(t *testing.T) {
	item, origin := fetchTestFeed(t, "<link>/</link>", "/img/1.png", rssFeedRequest{})

	if item.Link != origin+"/post/1" {
		t.Errorf("Link = %q, want %q", item.Link, origin+"/post/1")
	}
	if item.ChannelURL != origin {
		t.Errorf("ChannelURL = %q, want %q", item.ChannelURL, origin)
	}
	if item.ImageURL != origin+"/img/1.png" {
		t.Errorf("ImageURL = %q, want %q", item.ImageURL, origin+"/img/1.png")
	}
}

func TestRSSChannelURLFallsBackToFeedOrigin(t *testing.T) {
	item, origin := fetchTestFeed(t, "", "/img/1.png", rssFeedRequest{})

	if item.ChannelURL != origin {
		t.Errorf("ChannelURL = %q, want %q", item.ChannelURL, origin)
	}
	if item.ImageURL != origin+"/img/1.png" {
		t.Errorf("ImageURL = %q, want %q", item.ImageURL, origin+"/img/1.png")
	}
}

func TestRSSRelativeThumbnailUsesChannelLink(t *testing.T) {
	item, _ := fetchTestFeed(t, "<link>https://example.com/</link>", "/img/1.png", rssFeedRequest{})

	if item.ImageURL != "https://example.com/img/1.png" {
		t.Errorf("ImageURL = %q, want %q", item.ImageURL, "https://example.com/img/1.png")
	}
	if item.ChannelURL != "https://example.com" {
		t.Errorf("ChannelURL = %q, want %q", item.ChannelURL, "https://example.com")
	}
}

func TestRSSThumbnailLinkPrefix(t *testing.T) {
	item, _ := fetchTestFeed(t, "<link>https://example.com</link>", "/img/1.png", rssFeedRequest{ThumbnailLinkPrefix: "https://cdn.example.com/"})

	if item.ImageURL != "https://cdn.example.com/img/1.png" {
		t.Errorf("ImageURL = %q, want %q", item.ImageURL, "https://cdn.example.com/img/1.png")
	}
}

func TestRSSProtocolRelativeThumbnailIsNotPrefixed(t *testing.T) {
	item, _ := fetchTestFeed(t, "<link>https://example.com/</link>", "//cdn.example.net/img/1.png", rssFeedRequest{})

	if item.ImageURL != "//cdn.example.net/img/1.png" {
		t.Errorf("ImageURL = %q, want %q", item.ImageURL, "//cdn.example.net/img/1.png")
	}
}
