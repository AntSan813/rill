package api

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"html/template"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/AntSan813/rill/internal/store"
)

// The frontend imports this same content; the public policy and product copy
// remain readable without JavaScript and cannot diverge between renderers.
//
//go:embed public_content.json
var publicContentJSON []byte

type publicCopySection struct{ Title, Text string }
type publicCreators struct {
	Title, Text     string
	Features, Steps []publicCopySection
}
type publicLanding struct {
	Title, Text     string
	Intro           publicCopySection
	Features, Steps []publicCopySection
	StepsTitle      string `json:"steps_title"`
}
type publicInformation struct {
	About, Privacy []publicCopySection
	Landing        publicLanding
	Creators       publicCreators
	Contact        string
	PrivacyLinks   []publicReference `json:"privacy_links"`
}

var publicContent = func() publicInformation {
	var value publicInformation
	if err := json.Unmarshal(publicContentJSON, &value); err != nil {
		panic(err)
	}
	return value
}()

var publicPageTitle = regexp.MustCompile(`<title>[^<]*</title>`)

type publicHTMLPage struct {
	Title       string
	Contact     string
	Description string
	Sections    []publicCopySection
	Stations    []publicStationDetail
	Links       []publicReference
}

var publicHTMLTemplate = template.Must(template.New("public").Funcs(template.FuncMap{
	"demo": func(value publicSegment) bool {
		provenance := strings.ToLower(value.Writer + " " + value.Review + " " + value.AudioProvider.Name + " " + value.AudioProvider.Mode)
		return strings.Contains(provenance, "fixture") || strings.Contains(provenance, "preview") || strings.Contains(provenance, "demo")
	},
}).Parse(`<style>
.public-fallback{height:100dvh;display:flex;flex-direction:column;background:#1b1422;color:#f0eaf3;font:18px/1.6 system-ui,sans-serif}.public-fallback a{color:#e6bc6d}.public-fallback header,.public-fallback footer{padding:18px clamp(20px,6vw,80px);border-color:#493e50;border-style:solid;border-width:0 0 1px}.public-fallback footer{border-width:1px 0 0;font-size:14px}.public-fallback nav{display:flex;gap:24px;flex-wrap:wrap}.public-fallback .public-scroll{min-height:0;flex:1;overflow:auto;padding:40px clamp(20px,6vw,80px)}.public-fallback main{max-width:1000px;margin:auto}.public-fallback h1{font-size:clamp(36px,6vw,72px);line-height:1.1;letter-spacing:-.04em}.public-fallback h2{font-size:30px;line-height:1.2}.public-fallback article{padding:28px 0;border-bottom:1px solid #493e50}.public-fallback audio{width:min(100%,600px)}.public-fallback .muted{color:#beb0c6}.public-fallback .transcript{max-width:760px}.public-fallback .transcript p{margin:18px 0}html,body{margin:0;height:100%;overflow:hidden}
</style><div class="public-site public-fallback"><header><nav aria-label="Main"><a href="/">Rill</a><a href="/listen">Listen</a><a href="/create">Create</a><a href="/about">About</a><a href="/sign-in">Sign in</a></nav></header><div class="public-scroll"><main><h1>{{.Title}}</h1><p>{{.Description}}</p>{{range .Sections}}<section><h2>{{.Title}}</h2><p>{{.Text}}</p></section>{{end}}{{if .Links}}<section><h2>Advertising and privacy choices</h2><ul>{{range .Links}}<li><a href="{{.URL}}" rel="noreferrer">{{.Title}}</a></li>{{end}}</ul></section>{{end}}{{range .Stations}}{{$station := .}}<section><h2><a href="/listen/{{.Station.ID}}">{{.Station.Name}}</a></h2><p>{{.Station.Description}}</p>{{range .Segments}}<article><h3><a href="/listen/{{$station.Station.ID}}/{{.ID}}">{{.Title}}</a></h3><p class="muted">Published {{.PublishedAt.Format "2 January 2006"}} · {{if demo .}}Demo or preview recording{{else}}AI-generated hosts{{end}}</p><p>{{.Summary}}</p><audio controls preload="none" src="{{.AudioURL}}">Your browser does not support audio playback.</audio><details open><summary>Transcript</summary><div class="transcript">{{range .Transcript}}<p><strong>{{.Speaker}}</strong> {{.Text}}</p>{{end}}</div></details>{{if .Sources}}<p>Sources</p><ul>{{range .Sources}}<li><a href="{{.URL}}" rel="noreferrer">{{.Title}}</a></li>{{end}}</ul>{{end}}</article>{{end}}</section>{{end}}</main></div><footer><nav aria-label="Footer"><a href="/about">About Rill</a><a href="/privacy">Privacy</a>{{if .Contact}}<a href="mailto:{{.Contact}}">Contact</a>{{end}}<a href="/listen">Public listening</a></nav></footer></div>`))

// serveWebShell progressively enhances public pages: crawlers and browsers
// without JavaScript receive the same immutable publication DTO as React.
// React's createRoot replaces the fallback after session discovery.
func (s *Server) serveWebShell(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	public := r.URL.Path == "/" || r.URL.Path == "/about" || r.URL.Path == "/create" || r.URL.Path == "/privacy" || parts[0] == "listen" && len(parts) <= 3
	if !public {
		http.ServeFile(w, r, filepath.Join(s.WebDir, "index.html"))
		return
	}
	page := publicHTMLPage{Title: "Your world, in conversation.", Contact: s.publicContact(), Description: "Listen to public stories on Rill. Recorded conversations, their transcripts and source links are available without an account."}
	switch r.URL.Path {
	case "/about":
		page.Title, page.Description, page.Sections = "About Rill", "The news, told to you.", publicContent.About
	case "/create":
		page.Title, page.Description = publicContent.Creators.Title, publicContent.Creators.Text
		page.Sections = append(append([]publicCopySection{}, publicContent.Creators.Features...), publicContent.Creators.Steps...)
	case "/privacy":
		page.Title, page.Description, page.Sections = "Privacy", "How public listening, account access and browser settings work on Rill.", publicContent.Privacy
		page.Links = publicContent.PrivacyLinks
	default:
		if parts[0] == "listen" && len(parts) >= 2 {
			value, err := s.publicStationView(r.Context(), parts[1])
			if err != nil {
				s.publicHTMLFailure(w, r, err)
				return
			}
			if len(parts) == 3 {
				// Exact public permalinks remain readable beyond the bounded
				// browse window; they still require the current audience/cache.
				segment, err := s.publicSegmentView(r.Context(), parts[1], parts[2])
				if err != nil {
					s.publicHTMLFailure(w, r, err)
					return
				}
				value.Segments = []publicSegment{segment}
				page.Title, page.Description = segment.Title, value.Station.Name
			} else {
				page.Title, page.Description = value.Station.Name, value.Station.Description
			}
			page.Stations = []publicStationDetail{value}
		} else {
			values, err := s.publicCatalog(r.Context())
			if err != nil {
				s.publicHTMLFailure(w, r, err)
				return
			}
			if r.URL.Path == "/" {
				landing := publicContent.Landing
				page.Title, page.Description = landing.Title, landing.Text
				// The steps read as one paragraph under their heading without JavaScript.
				steps := make([]string, len(landing.Steps))
				for i, step := range landing.Steps {
					steps[i] = step.Text
				}
				page.Sections = append(append([]publicCopySection{landing.Intro}, landing.Features...), publicCopySection{Title: landing.StepsTitle, Text: strings.Join(steps, " ")})
			}
			// Keep the landing/discovery document concise; each station has
			// its own full transcript page and native audio controls.
			if len(values) > 6 {
				values = values[:6]
			}
			for i := range values {
				if len(values[i].Segments) > 3 {
					values[i].Segments = values[i].Segments[:3]
				}
			}
			page.Stations = values
		}
	}
	raw, err := os.ReadFile(filepath.Join(s.WebDir, "index.html"))
	if err != nil {
		s.publicHTMLFailure(w, r, err)
		return
	}
	var fallback bytes.Buffer
	if err := publicHTMLTemplate.Execute(&fallback, page); err != nil {
		s.publicHTMLFailure(w, r, err)
		return
	}
	raw = bytes.Replace(raw, []byte(`<div id="root"></div>`), append(append([]byte(`<div id="root">`), fallback.Bytes()...), []byte(`</div>`)...), 1)
	if page.Contact != "" {
		meta := []byte(`<meta name="rill-public-contact" content="` + template.HTMLEscapeString(page.Contact) + `" /></head>`)
		raw = bytes.Replace(raw, []byte(`</head>`), meta, 1)
	}
	raw = publicPageTitle.ReplaceAllFunc(raw, func([]byte) []byte {
		return []byte("<title>" + template.HTMLEscapeString(page.Title) + " · Rill</title>")
	})
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if r.Method != http.MethodHead {
		w.Write(raw)
	}
}

func (s *Server) publicHTMLFailure(w http.ResponseWriter, r *http.Request, err error) {
	w.Header().Set("Cache-Control", "private, no-store")
	if errors.Is(err, store.ErrNotFound) {
		http.Error(w, "This public recording or station is unavailable.", http.StatusNotFound)
		return
	}
	s.fail(w, err)
}
