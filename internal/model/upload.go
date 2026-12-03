// File: internal/model/upload.go
package model

type ImageUploadResponse struct {
	ImageURL string `json:"imageUrl"`
	WidthPX  int    `json:"widthPx"`
	HeightPX int    `json:"heightPx"`
}