package http

type TTSRequest struct {
	Text string `json:"text"`
	Wait bool   `json:"wait"`
}

type LightRequest struct {
	Action     string    `json:"action"`
	EntityID   string    `json:"entity_id"`
	Brightness int       `json:"brightness"`
	Color      ColorJSON `json:"color"`
}

type ColorJSON struct {
	R int `json:"r"`
	G int `json:"g"`
	B int `json:"b"`
}

type VolumeRequest struct {
	Level float32 `json:"level"`
}

type SuccessResponse struct {
	Success bool   `json:"success"`
	Message string `json:"message"`
}
