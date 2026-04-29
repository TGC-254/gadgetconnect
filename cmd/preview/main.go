// Command preview shows formatted WhatsApp message templates
// with sample data so you can review before going live.
//
// Usage: go run ./cmd/preview
package main

import (
	"fmt"

	"gadgetconnect/internal/messaging"
)

func main() {
	fmt.Println(messaging.TestPreview())
}
