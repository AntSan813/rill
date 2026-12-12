package api

import "github.com/AntSan813/rill/internal/acquisition"

// sourceConnectors keeps acquisition and draft preview on the same registry.
func (s *Server) sourceConnectors() acquisition.Registry {
	if s.Connectors != nil {
		return s.Connectors
	}
	return acquisition.Registry{
		"rss":     acquisition.RSS{Client: s.FeedClient},
		"website": acquisition.Website{Client: s.FeedClient, Links: s.Store},
		"bluesky": acquisition.Bluesky{Client: s.FeedClient},
	}
}
