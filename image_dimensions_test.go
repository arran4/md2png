package md2png

import "testing"

func TestComputeImageDimensions(t *testing.T) {
	tests := []struct {
		name          string
		request       imageDimensionRequest
		width, height int
	}{
		{"natural", imageDimensionRequest{OriginalWidth: 100, OriginalHeight: 50}, 100, 50},
		{"unrequested values ignored", imageDimensionRequest{OriginalWidth: 100, OriginalHeight: 50, RequestedWidth: 200, RequestedHeight: 400}, 100, 50},
		{"width only", imageDimensionRequest{OriginalWidth: 100, OriginalHeight: 50, HasWidth: true, RequestedWidth: 60}, 60, 30},
		{"height only", imageDimensionRequest{OriginalWidth: 100, OriginalHeight: 50, HasHeight: true, RequestedHeight: 20}, 40, 20},
		{"both override aspect", imageDimensionRequest{OriginalWidth: 100, OriginalHeight: 50, HasWidth: true, HasHeight: true, RequestedWidth: 80, RequestedHeight: 80}, 80, 80},
		{"explicit width permits upscale", imageDimensionRequest{OriginalWidth: 100, OriginalHeight: 50, HasWidth: true, RequestedWidth: 200}, 200, 100},
		{"explicit height permits upscale", imageDimensionRequest{OriginalWidth: 100, OriginalHeight: 50, HasHeight: true, RequestedHeight: 100}, 200, 100},
		{"upscale permission retains natural", imageDimensionRequest{OriginalWidth: 100, OriginalHeight: 50, AllowUpscale: true}, 100, 50},
		{"round derived height", imageDimensionRequest{OriginalWidth: 3, OriginalHeight: 2, HasWidth: true, RequestedWidth: 4}, 4, 3},
		{"round derived width", imageDimensionRequest{OriginalWidth: 2, OriginalHeight: 3, HasHeight: true, RequestedHeight: 4}, 3, 4},
		{"derived height minimum", imageDimensionRequest{OriginalWidth: 1000, OriginalHeight: 1, HasWidth: true, RequestedWidth: 1}, 1, 1},
		{"derived width minimum", imageDimensionRequest{OriginalWidth: 1, OriginalHeight: 1000, HasHeight: true, RequestedHeight: 1}, 1, 1},
		{"invalid source width", imageDimensionRequest{OriginalWidth: 0, OriginalHeight: 50, HasWidth: true, RequestedWidth: 10, AvailableWidth: 1}, 0, 50},
		{"invalid source height", imageDimensionRequest{OriginalWidth: 100, OriginalHeight: -1, HasHeight: true, RequestedHeight: 10}, 100, -1},
		{"content width", imageDimensionRequest{OriginalWidth: 100, OriginalHeight: 50, AvailableWidth: 40}, 40, 20},
		{"content height rounding", imageDimensionRequest{OriginalWidth: 1000, OriginalHeight: 1, AvailableWidth: 1}, 1, 1},
		{"policy width", imageDimensionRequest{OriginalWidth: 100, OriginalHeight: 50, Policy: ImagePolicy{MaxImageWidth: 40}}, 40, 20},
		{"policy height", imageDimensionRequest{OriginalWidth: 100, OriginalHeight: 50, Policy: ImagePolicy{MaxImageHeight: 20}}, 40, 20},
		{"policy pixels", imageDimensionRequest{OriginalWidth: 100, OriginalHeight: 50, Policy: ImagePolicy{MaxImagePixels: 1000}}, 44, 22},
		{"policy height minimum width", imageDimensionRequest{OriginalWidth: 1, OriginalHeight: 1000, Policy: ImagePolicy{MaxImageHeight: 1}}, 1, 1},
		{"policy pixels minimum", imageDimensionRequest{OriginalWidth: 100, OriginalHeight: 100, Policy: ImagePolicy{MaxImagePixels: 1}}, 1, 1},
		{"large dimensions", imageDimensionRequest{OriginalWidth: 1000000000, OriginalHeight: 500000000, Policy: ImagePolicy{MaxImagePixels: 1000000}}, 1414, 707},
		{"limits in order", imageDimensionRequest{OriginalWidth: 400, OriginalHeight: 200, AvailableWidth: 300, Policy: ImagePolicy{MaxImageWidth: 240, MaxImageHeight: 80, MaxImagePixels: 3200}}, 80, 40},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w, h := computeImageDimensions(tt.request)
			if w != tt.width || h != tt.height {
				t.Fatalf("dimensions = %dx%d, want %dx%d", w, h, tt.width, tt.height)
			}
		})
	}
}
