package sniff

import "time"

type Config struct {
	Enabled             bool
	Interface           string
	OutputDir           string
	SampleDir           string
	ProviderDir         string
	ActiveProvider      string
	MaxBodyBytes        int
	RetentionHours      int
	AutoExtractCreds    bool
	OnCredentialsUpdate func(changes map[string]string)
}

type Status struct {
	Enabled           bool      `json:"enabled"`
	Running           bool      `json:"running"`
	Interface         string    `json:"interface"`
	OutputDir         string    `json:"outputDir"`
	SampleDir         string    `json:"sampleDir"`
	AutoExtractCreds  bool      `json:"autoExtractCreds"`
	HTTPRecords       uint64    `json:"httpRecords"`
	CandidateCount    int       `json:"candidateCount"`
	CredentialUpdates uint64    `json:"credentialUpdates"`
	LastCandidateAt   time.Time `json:"lastCandidateAt,omitempty"`
	LastCredentialAt  time.Time `json:"lastCredentialAt,omitempty"`
	LastError         string    `json:"lastError,omitempty"`
}

type HTTPRecord struct {
	ID              string       `json:"id"`
	FirstSeen       time.Time    `json:"firstSeen"`
	LastSeen        time.Time    `json:"lastSeen"`
	SourceInterface string       `json:"sourceInterface"`
	Request         HTTPMessage  `json:"request"`
	Response        HTTPResponse `json:"response"`
	Classification  Result       `json:"classification"`
	Privacy         PrivacyInfo  `json:"privacy"`
}

type HTTPMessage struct {
	Method     string            `json:"method,omitempty"`
	URL        string            `json:"url,omitempty"`
	Host       string            `json:"host,omitempty"`
	Path       string            `json:"path,omitempty"`
	Query      string            `json:"query,omitempty"`
	Headers    map[string]string `json:"headers,omitempty"`
	BodySample string            `json:"bodySample,omitempty"`
	BodyHash   string            `json:"bodyHash,omitempty"`
	BodyBytes  int               `json:"bodyBytes,omitempty"`
}

type HTTPResponse struct {
	Status      int               `json:"status,omitempty"`
	Headers     map[string]string `json:"headers,omitempty"`
	ContentType string            `json:"contentType,omitempty"`
	BodySample  string            `json:"bodySample,omitempty"`
	BodyHash    string            `json:"bodyHash,omitempty"`
	BodyBytes   int               `json:"bodyBytes,omitempty"`
}

type PrivacyInfo struct {
	SensitiveFields []string `json:"sensitiveFields,omitempty"`
	Redacted        bool     `json:"redacted"`
}

type Result struct {
	Type             string            `json:"type"`
	Confidence       float64           `json:"confidence"`
	Evidence         []string          `json:"evidence,omitempty"`
	SuggestedMapping map[string]string `json:"suggestedMapping,omitempty"`
}

type ConfirmRequest struct {
	ID             string            `json:"id"`
	ProviderName   string            `json:"providerName"`
	Type           string            `json:"type"`
	FieldMapping   map[string]string `json:"fieldMapping"`
	TrustedPrivate map[string]string `json:"trustedPrivate"`
	IncludePrivate bool              `json:"includePrivate"`
}

type TemplateSummary struct {
	Name       string    `json:"name"`
	UpdatedAt  time.Time `json:"updatedAt"`
	HasPrivate bool      `json:"hasPrivate"`
}

type GenerateRequest struct {
	ProviderName string `json:"providerName"`
	Preview      bool   `json:"preview"`
}

type GenerateResult struct {
	ProviderName string            `json:"providerName"`
	Files        map[string]string `json:"files"`
	ProviderJS   string            `json:"providerJs,omitempty"`
	ModelsJSON   string            `json:"modelsJson,omitempty"`
	MetadataJSON string            `json:"metadataJson,omitempty"`
	SnippetsJSON string            `json:"snippetsJson,omitempty"`
}

type Snippet struct {
	ID                string            `json:"id"`
	Title             string            `json:"title"`
	Method            string            `json:"method"`
	Path              string            `json:"path"`
	Category          string            `json:"category"`
	Tags              []string          `json:"tags"`
	Description       string            `json:"description,omitempty"`
	SnippetFile       string            `json:"snippetFile"`
	UsedByStandardAPI string            `json:"usedByStandardApi,omitempty"`
	Params            []SnippetParam    `json:"params,omitempty"`
	Headers           map[string]string `json:"headers,omitempty"`
	ResponseSample    string            `json:"responseSample,omitempty"`
}

type SnippetParam struct {
	Name   string `json:"name"`
	Source string `json:"source"`
}

type ProviderTemplate struct {
	Name      string              `json:"name"`
	UpdatedAt time.Time           `json:"updatedAt"`
	Endpoints map[string]Endpoint `json:"endpoints"`
}

type Endpoint struct {
	Method       string            `json:"method"`
	URL          string            `json:"url"`
	Headers      map[string]string `json:"headers,omitempty"`
	BodyTemplate string            `json:"bodyTemplate,omitempty"`
	Mapping      map[string]string `json:"mapping,omitempty"`
}

type PrivateTemplate struct {
	Name      string            `json:"name"`
	UpdatedAt time.Time         `json:"updatedAt"`
	Values    map[string]string `json:"values"`
}
