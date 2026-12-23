package backend

type PayRequest struct {
	Phone    string  `json:"phone"`
	Amount   float64 `json:"amount"`
	Mac      string  `json:"mac"`
	RouterIp string  `json:"router_ip"`
	DeviceName string `json:"device_name,omitempty"`
	Description string  `json:"description"` // e.g., "200MB 1 Hr", "1 Active Hour"
}

type ReconnectRequest struct {
	Phone string `json:"phone"`
	Mac   string `json:"mac"`
}

type VoucherRequest struct {
	Code string `json:"code"`
	Mac  string `json:"mac"`
	Phone    string  `json:"phone"`
}