package googlegenerative

import (
	"errors"
	"net/url"
	"regexp"
	"strings"

	"github.com/tokove/gi/ai"
)

var locationName = regexp.MustCompile("^[a-z0-9-]+$")

// VertexAPI supports express API keys and project-scoped access tokens.
func VertexAPI(project, location string) ai.ProviderStreams {
	return api(func(o ai.StreamOptions) (string, error) {
		if !strings.HasPrefix(o.APIKey, "Bearer ") && o.Headers.Get("Authorization") == "" {
			return "https://aiplatform.googleapis.com/v1/publishers/google", nil
		}
		if project == "" || !locationName.MatchString(location) {
			return "", errors.New("vertex: expected project and location")
		}
		prefix := ""
		if location != "global" {
			prefix = location + "-"
		}
		return "https://" + prefix + "aiplatform.googleapis.com/v1/projects/" + url.PathEscape(project) + "/locations/" + location + "/publishers/google", nil
	})
}
