package app

import (
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/iRavenIO/odin/pkg/clock"
	"github.com/iRavenIO/odin/pkg/errs"
	"github.com/iRavenIO/odin/pkg/install"
	"github.com/stretchr/testify/require"
)

// The file and the routes that the services register describe the same thing.
func TestOpenAPI_AgreesWithRoutes(t *testing.T) {
	doc, err := openapi3.NewLoader().LoadFromFile("../../openapi.yaml")
	require.NoError(t, err)
	require.NoError(t, doc.Validate(t.Context()))
	var described, served []string
	for path, item := range doc.Paths.Map() {
		for method := range item.Operations() {
			described = append(described, strings.ToUpper(method)+" "+path)
		}
	}
	for _, service := range Services {
		p := &program{service: service, boot: boot{baseURL: "https://brokkr.test"}, objects: &objects{}, settings: Settings()}
		p.install = install.NewReader(nil, clock.System{})
		for _, r := range p.router().Routes() {
			served = append(served, strings.ReplaceAll(r.Pattern, "...}", "}"))
		}
	}
	require.ElementsMatch(t, served, described)
}

// Every code that a route of Brokkr answers beside the common ones stands in the description, with its status.
func TestOpenAPI_NamesTheErrors(t *testing.T) {
	doc, err := openapi3.NewLoader().LoadFromFile("../../openapi.yaml")
	require.NoError(t, err)
	named := map[string]bool{}
	for _, item := range doc.Paths.Map() {
		for _, operation := range item.Operations() {
			for status, answer := range operation.Responses.Map() {
				for _, code := range regexp.MustCompile("`([a-z_]+)`").FindAllStringSubmatch(*answer.Value.Description, -1) {
					if status != "200" && status != "201" {
						require.Equal(t, status, strconv.Itoa(errs.New(code[1]).Status), code[1])
						named[code[1]] = true
					}
				}
			}
		}
	}
	for _, code := range []string{"name_taken", "name_too_close", "too_many_entries", "group_unknown", "owner_unknown", "groups_unavailable",
		"version_conflict", "idempotency_conflict", "forbidden", "attributes_missing", "not_found", "invalid_request",
		"bundle_invalid", "bundle_too_large", "kind_unknown", "too_many_versions", "rate_limited", "publish_busy",
		"self_check", "sign_in_again", "version_state", "fact_not_accepted", "version_blocked", "too_many_blocked", "block_not_done", "block_recorded",
		"account_unconfirmed", "identities_unknown", "sign_in_stronger", "right_missing"} {
		require.True(t, named[code], code)
	}
}
