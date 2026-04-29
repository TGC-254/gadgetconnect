package messaging

import "strings"

// ProductCategory represents a type of gadget the customer owns.
type ProductCategory string

const (
	CategoryPhone      ProductCategory = "phone"
	CategoryLaptop     ProductCategory = "laptop"
	CategorySmartwatch ProductCategory = "smartwatch"
	CategoryTablet     ProductCategory = "tablet"
	CategoryEarbuds    ProductCategory = "earbuds"
	CategoryUnknown    ProductCategory = "unknown"
)

// Recommendation represents a product suggestion tied to what the customer owns.
type Recommendation struct {
	Pitch   string // why they need it
	Product string // what to suggest
}

// GetRecommendations returns contextual product suggestions based on
// what the customer already bought. Focuses on protection, productivity,
// and lifestyle enhancement.
func GetRecommendations(productName string) []Recommendation {
	category := classifyProduct(productName)

	switch category {
	case CategoryPhone:
		return []Recommendation{
			{Pitch: "Keep your " + productName + " scratch-free", Product: "Tempered glass screen protector"},
			{Pitch: "Drop protection for everyday use", Product: "Shockproof phone case"},
			{Pitch: "Never run out of charge on the go", Product: "20,000mAh power bank"},
			{Pitch: "Wireless charging without the cables", Product: "Fast wireless charger"},
			{Pitch: "Great sound for calls and music", Product: "Wireless earbuds"},
		}
	case CategoryLaptop:
		return []Recommendation{
			{Pitch: "Protect it when you're on the move", Product: "Laptop sleeve/bag"},
			{Pitch: "Work comfortably for longer hours", Product: "Laptop stand + wireless keyboard"},
			{Pitch: "Never lose your work to a power outage", Product: "UPS / surge protector"},
			{Pitch: "Take notes like paper, but digital", Product: "reMarkable tablet / stylus notepad"},
			{Pitch: "Extend your screen real estate", Product: "Portable monitor"},
		}
	case CategorySmartwatch:
		return []Recommendation{
			{Pitch: "Protect the screen from scratches", Product: "Smartwatch screen protector"},
			{Pitch: "Switch up your style", Product: "Extra watch straps/bands"},
			{Pitch: "Keep it charged on the go", Product: "Portable watch charger"},
			{Pitch: "Pair with great sound", Product: "Wireless earbuds"},
		}
	case CategoryTablet:
		return []Recommendation{
			{Pitch: "Stand it up and protect it", Product: "Tablet case with stand"},
			{Pitch: "Write and draw naturally", Product: "Stylus pen"},
			{Pitch: "Turn it into a workstation", Product: "Bluetooth keyboard"},
			{Pitch: "Protect the screen", Product: "Tempered glass screen protector"},
		}
	case CategoryEarbuds:
		return []Recommendation{
			{Pitch: "Keep them safe and clean", Product: "Earbuds protective case"},
			{Pitch: "Better fit for workouts", Product: "Memory foam ear tips"},
			{Pitch: "Charge everything from one spot", Product: "Multi-device charging station"},
		}
	default:
		return []Recommendation{
			{Pitch: "Protect your gadget on the go", Product: "Protective case/sleeve"},
			{Pitch: "Keep it powered up", Product: "Fast charger + power bank"},
			{Pitch: "Level up your setup", Product: "Check our new arrivals"},
		}
	}
}

// classifyProduct determines the product category from its name using keyword matching.
func classifyProduct(name string) ProductCategory {
	lower := strings.ToLower(name)

	phoneKeywords := []string{"iphone", "samsung galaxy s", "samsung galaxy a", "pixel", "redmi", "tecno", "infinix", "oppo", "vivo", "phone", "samsung galaxy z"}
	for _, kw := range phoneKeywords {
		if strings.Contains(lower, kw) {
			return CategoryPhone
		}
	}

	laptopKeywords := []string{"laptop", "macbook", "thinkpad", "chromebook", "elitebook", "ideapad", "pavilion", "inspiron", "surface pro", "surface laptop"}
	for _, kw := range laptopKeywords {
		if strings.Contains(lower, kw) {
			return CategoryLaptop
		}
	}

	watchKeywords := []string{"watch", "band", "fitbit", "garmin"}
	for _, kw := range watchKeywords {
		if strings.Contains(lower, kw) {
			return CategorySmartwatch
		}
	}

	tabletKeywords := []string{"ipad", "tab ", "tablet", "galaxy tab"}
	for _, kw := range tabletKeywords {
		if strings.Contains(lower, kw) {
			return CategoryTablet
		}
	}

	earbudKeywords := []string{"earbud", "airpod", "buds", "headphone", "headset"}
	for _, kw := range earbudKeywords {
		if strings.Contains(lower, kw) {
			return CategoryEarbuds
		}
	}

	return CategoryUnknown
}
