package agentstate

const MaxSessions = 1000

type Connection struct {
	ID       string `json:"id"`
	UserID   int64  `json:"user_id"`
	NodeID   int64  `json:"node_id"`
	IP       string `json:"ip"`
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Network  string `json:"network"`
	Started  int64  `json:"started"`
	Active   int64  `json:"active"`
	Upload   int64  `json:"upload"`
	Download int64  `json:"download"`
}

type Network struct {
	TX   int64   `json:"tx"`
	RX   int64   `json:"rx"`
	Load float64 `json:"load"`
}

type Activity struct {
	Network *Network `json:"network,omitempty"`
	TCP     int      `json:"tcp"`
	UDP     int      `json:"udp"`
}

type SpeedTask struct {
	ID  string `json:"id"`
	Tag string `json:"tag"`
}

type SpeedResult struct {
	ID             string  `json:"id"`
	LatencyMS      float64 `json:"latency_ms"`
	ICMPLost       *int    `json:"icmp_lost,omitempty"`
	Failures       int     `json:"failures"`
	BytesPerSecond int64   `json:"bytes_per_second"`
	Error          string  `json:"error,omitempty"`
}

type LiveReport struct {
	Activity
	Generation  string       `json:"generation"`
	Connections []Connection `json:"connections"`
	Result      *SpeedResult `json:"result,omitempty"`
	Busy        bool         `json:"busy,omitempty"`
}

type LiveCommands struct {
	Watch   bool       `json:"watch"`
	Targets bool       `json:"targets"`
	Close   []string   `json:"close,omitempty"`
	Test    *SpeedTask `json:"test,omitempty"`
}
