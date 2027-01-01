# imageutil

Fits an image to a vision model's dimension and payload limits, reading the format from the bytes instead of the file name.

## Prepare an image file for a model

```go
package main

import (
	"fmt"

	"github.com/seriousben/agent-pieces/imageutil"
)

func main() {
	// A WEBP, or anything over the size limits, comes back re-encoded as PNG
	// or JPEG. An image already within limits comes back unchanged.
	img, err := imageutil.LoadForModel("screenshot.webp")
	if err != nil {
		fmt.Println(err)
		return
	}
	fmt.Println(img.MediaType, len(img.Data), img.Filename)
}
```

## Fit bytes you already hold

```go
// webp bytes decode, then come back as image/png because the standard
// library cannot encode WEBP.
data, mediaType, note, err := imageutil.ResizeForModel(raw)
```

## Find images named in a message

```go
package main

import (
	"fmt"

	"github.com/seriousben/agent-pieces/imageutil"
)

func main() {
	workDir := "/work"
	// Whitespace-separated tokens that resolve to an existing image file, with
	// or without a leading @, come back as absolute paths in order.
	for _, path := range imageutil.DetectImagePaths("look at @shots/error.png and tray.jpg", workDir) {
		img, err := imageutil.LoadForModel(path)
		if err != nil {
			fmt.Println(err)
			continue
		}
		fmt.Println(path, img.MediaType)
	}
}
```
