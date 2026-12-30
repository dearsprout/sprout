package proactivity

import (
	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	"strings"
)

func SearchConnectorCapabilities(definitions []connectorcontract.ResearchDefinition, query string) proactivitydata.CapabilityConnectorSearch {
	result := proactivitydata.CapabilityConnectorSearch{Query: query, Status: "empty", Definitions: []connectorcontract.ResearchDefinition{}}
	needle := strings.ToLower(query)
	for _, definition := range definitions {
		matches := strings.Contains(strings.ToLower(definition.ID+" "+definition.Name+" "+definition.Description), needle)
		for _, method := range definition.Methods {
			matches = matches || strings.Contains(strings.ToLower(method.ID+" "+method.Name), needle)
		}
		if !matches {
			continue
		}
		if len(result.Definitions) == 6 {
			result.Truncated = true
			break
		}
		result.Definitions = append(result.Definitions, definition)
	}
	if len(result.Definitions) > 0 {
		result.Status = "found"
	}
	return result
}
