package main

import "time"

type Config struct {
	BankSources             []string         `json:"bankSources"`
	Meituan                 MeituanConfig    `json:"meituan"`
	RegionRequestIntervalMS int              `json:"regionRequestIntervalMs"`
	Addr                    string           `json:"addr"`
	DataDir                 string           `json:"dataDir"`
	StaticDir               string           `json:"staticDir"`
	SyncIntervalMinutes     int              `json:"syncIntervalMinutes"`
	ConvertCacheTTLMinutes  int              `json:"convertCacheTTLMinutes"`
	FeedbackThreshold       int              `json:"feedbackThreshold"`
	IPHashSalt              string           `json:"ipHashSalt"`
	AdminToken              string           `json:"adminToken"`
	XHSGPT                  xhsGPTConfig     `json:"xhsGPT"`
	AlertWebhookURL         string           `json:"alertWebhookURL"`
	IncludeSeedFallback     bool             `json:"includeSeedFallback"`
	Jutuike                 JutuikeConfig    `json:"jutuike"`
	RSSSources              []RSSSource      `json:"rssSources"`
	CPSSources              []CPSSource      `json:"cpsSources"`
	ConvertAPI              ConvertAPIConfig `json:"convertAPI"`
}

type MeituanConfig struct {
	Enabled   bool     `json:"enabled"`
	AppKey    string   `json:"appKey"`
	AppSecret string   `json:"appSecret"`
	CityCodes []string `json:"cityCodes"`
	SID       string   `json:"sid"`
}

type JutuikeConfig struct {
	MeituanCoupons   bool           `json:"meituanCoupons"`
	TaobaoFlash      bool           `json:"taobaoFlash"`
	CheckTaobaoLinks bool           `json:"checkTaobaoLinks"`
	DealsEnabled     bool           `json:"dealsEnabled"`
	JutuikeCityID    map[string]int `json:"jutuikeCityId"`
	Cat0IDs          []int          `json:"cat0Ids"`
	DealsURL         string         `json:"dealsUrl"`
	Enabled          bool           `json:"enabled"`
	PubID            string         `json:"pubId"`
	APIKey           string         `json:"apiKey"`
	DefaultSID       string         `json:"defaultSid"`
	ActListURL       string         `json:"actListUrl"`
	ConvertURL       string         `json:"convertUrl"`
	PageSize         int            `json:"pageSize"`
	MaxPages         int            `json:"maxPages"`
}

type RSSSource struct {
	Name         string   `json:"name"`
	Enabled      bool     `json:"enabled"`
	URL          string   `json:"url"`
	Category     string   `json:"category"`
	Platform     string   `json:"platform"`
	PlatformType string   `json:"platformType"`
	Region       []string `json:"region"`
	Tags         []string `json:"tags"`
	IsAffiliate  bool     `json:"isAffiliate"`
}

type CPSSource struct {
	Name         string            `json:"name"`
	Enabled      bool              `json:"enabled"`
	URL          string            `json:"url"`
	APIKey       string            `json:"apiKey"`
	APIKeyParam  string            `json:"apiKeyParam"`
	PID          string            `json:"pid"`
	PIDParam     string            `json:"pidParam"`
	Params       map[string]string `json:"params"`
	Headers      map[string]string `json:"headers"`
	Category     string            `json:"category"`
	Platform     string            `json:"platform"`
	PlatformType string            `json:"platformType"`
	Region       []string          `json:"region"`
	IsAffiliate  bool              `json:"isAffiliate"`
}

type ConvertAPIConfig struct {
	Enabled        bool   `json:"enabled"`
	URL            string `json:"url"`
	APIKey         string `json:"apiKey"`
	PID            string `json:"pid"`
	TimeoutSeconds int    `json:"timeoutSeconds"`
}

type Activity struct {
	StartTime     int64    `json:"startTime,omitempty"`
	CardType      string   `json:"cardType,omitempty"`
	RegionScope   string   `json:"regionScope"`
	RegionCodes   []string `json:"regionCodes"`
	BizLine       int      `json:"bizLine,omitempty"`
	EndTime       int64    `json:"endTime,omitempty"`
	ID            string   `json:"id"`
	ExternalID    string   `json:"externalId,omitempty"`
	Category      string   `json:"category"`
	Platform      string   `json:"platform"`
	PlatformType  string   `json:"platformType"`
	Icon          string   `json:"icon,omitempty"`
	Banner        string   `json:"banner,omitempty"`
	Title         string   `json:"title"`
	Description   string   `json:"description"`
	Region        []string `json:"region"`
	Tags          []string `json:"tags"`
	Expires       string   `json:"expires"`
	Updated       string   `json:"updated"`
	Amount        float64  `json:"amount"`
	DiscountLabel string   `json:"discountLabel,omitempty"`
	ClickCount    int      `json:"clickCount,omitempty"`
	Status        string   `json:"status"`
	Fresh         bool     `json:"fresh"`
	Code          string   `json:"code"`
	Link          string   `json:"link,omitempty"`
	Steps         []string `json:"steps"`
	Source        string   `json:"source"`
	SourceType    string   `json:"sourceType,omitempty"`
	IsAffiliate   bool     `json:"isAffiliate,omitempty"`
	NeedConvert   bool     `json:"needConvert,omitempty"`
	Note          string   `json:"note,omitempty"`
}

type ActivitiesResponse struct {
	PlatformCounts map[string]int `json:"platformCounts,omitempty"`
	Valid          int            `json:"valid"`
	Counts         map[string]int `json:"counts,omitempty"`
	Platforms      []string       `json:"platforms,omitempty"`
	Hot            []Activity     `json:"hot,omitempty"`
	Page           int            `json:"page,omitempty"`
	PageSize       int            `json:"pageSize,omitempty"`
	Mode           string         `json:"mode"`
	SyncedAt       string         `json:"syncedAt"`
	Total          int            `json:"total"`
	Activities     []Activity     `json:"activities"`
}

type ConvertRequest struct {
	ID  string `json:"id"`
	SID string `json:"sid,omitempty"`
}

type ConvertResponse struct {
	ID          string `json:"id"`
	Code        string `json:"code,omitempty"`
	Link        string `json:"link,omitempty"`
	MiniCode    string `json:"miniCode,omitempty"`
	IsAffiliate bool   `json:"isAffiliate"`
	Cached      bool   `json:"cached"`
	ExpiresAt   string `json:"expiresAt"`
}

type FeedbackRequest struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

type FeedbackRecord struct {
	ID        string    `json:"id"`
	Text      string    `json:"text"`
	IPHash    string    `json:"ipHash"`
	CreatedAt time.Time `json:"createdAt"`
}

type FeedbackResponse struct {
	OK          bool   `json:"ok"`
	Status      string `json:"status"`
	RecentCount int    `json:"recentCount"`
	AutoPending bool   `json:"autoPending"`
	Message     string `json:"message"`
}

type ClickLog struct {
	ID        string    `json:"id"`
	SID       string    `json:"sid,omitempty"`
	IPHash    string    `json:"ipHash"`
	UserAgent string    `json:"userAgent,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
}

type SyncResult struct {
	SyncedAt      string   `json:"syncedAt"`
	Mode          string   `json:"mode"`
	Total         int      `json:"total"`
	IngestedCount int      `json:"ingestedCount"`
	SourcesOK     []string `json:"sourcesOk"`
	Errors        []string `json:"errors,omitempty"`
	ProductPages  int      `json:"productPages,omitempty"`
	ProductSynced string   `json:"productSyncedAt,omitempty"`
	ProductErrors []string `json:"productErrors,omitempty"`
}
