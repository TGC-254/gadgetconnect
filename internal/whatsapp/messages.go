package whatsapp

import (
	"strings"

	"gadgetconnect/internal/attio"
)

type MessageTemplate struct {
	Key        string
	Body       string
	TemplateID string
	Variables  map[string]string
}

type MessageBuilder struct{}

func NewMessageBuilder() MessageBuilder {
	return MessageBuilder{}
}

func (MessageBuilder) WorkflowMessage(workflowKey string, customer attio.Customer) MessageTemplate {
	name := firstName(customer.Name)
	product := strings.TrimSpace(customer.LastProductPurchased)

	switch workflowKey {
	case "risk_customer_recovery":
		return MessageTemplate{
			Key:  workflowKey,
			Body: "Hi " + name + ", checking in from Gadget Connect. Do you need help with your device, charger, case, screen protector, or replacement accessories?",
			Variables: map[string]string{
				"name": name,
			},
		}
	case "lapsed_customer_reactivation":
		return MessageTemplate{
			Key:  workflowKey,
			Body: "Hi " + name + ", it's been a while since your last Gadget Connect purchase. We have new phone deals and accessories available. Would you like a quick recommendation?",
			Variables: map[string]string{
				"name": name,
			},
		}
	case "active_customer_upsell":
		if product != "" {
			return MessageTemplate{
				Key:  workflowKey,
				Body: "Hi " + name + ", thanks for buying the " + product + " from Gadget Connect. We have matching cases, screen protectors, and fast chargers available. Would you like options?",
				Variables: map[string]string{
					"name":         name,
					"product_name": product,
				},
			}
		}
		return MessageTemplate{
			Key:  workflowKey,
			Body: "Hi " + name + ", thanks for shopping with Gadget Connect. Would you like us to recommend a case, screen protector, charger, or earbuds that match your device?",
			Variables: map[string]string{
				"name": name,
			},
		}
	case "new_customer_welcome":
		return MessageTemplate{
			Key:  workflowKey,
			Body: "Hi " + name + ", welcome to Gadget Connect. We can help with phones, accessories, repairs, and recommendations. Reply here if you need anything.",
			Variables: map[string]string{
				"name": name,
			},
		}
	case "vip_customer_assistance":
		return MessageTemplate{
			Key:  workflowKey,
			Body: "Hi " + name + ", this is Gadget Connect. We'd be happy to help you with priority recommendations, accessories, or support whenever you need.",
			Variables: map[string]string{
				"name": name,
			},
		}
	default:
		return MessageTemplate{
			Key:  workflowKey,
			Body: "Hi " + name + ", this is Gadget Connect. Reply here if you need help with phones, accessories, repairs, or recommendations.",
			Variables: map[string]string{
				"name": name,
			},
		}
	}
}

func (MessageBuilder) OptOutConfirmation(name string) string {
	return "No problem, " + firstName(name) + ". You won't receive WhatsApp updates from us anymore."
}

func (MessageBuilder) InterestHandoff(name string) string {
	return "Thanks " + firstName(name) + ". A Gadget Connect team member will send you the best options shortly."
}

func (MessageBuilder) SupportHandoff(name string) string {
	return "Sorry about that " + firstName(name) + ". We've created a support follow-up and our team will assist you."
}

func (MessageBuilder) UnknownReply(name string) string {
	return "Thanks " + firstName(name) + ", we've received your message. A Gadget Connect team member will follow up shortly."
}

func (MessageBuilder) ProductCategoryReply(name, category, link string) string {
	label := pluralCategory(category)
	return "Great " + firstName(name) + ". Here are available " + label + " from Gadget Connect:\n" + link + "\n\nWould you like Type-C, iPhone, or fast charging?"
}

func firstName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return "there"
	}
	return strings.Fields(name)[0]
}

func pluralCategory(category string) string {
	switch strings.ToLower(strings.TrimSpace(category)) {
	case "charger":
		return "chargers"
	case "case":
		return "cases"
	case "screen protector":
		return "screen protectors"
	case "accessories":
		return "accessories"
	case "iphone":
		return "iPhone options"
	case "samsung":
		return "Samsung options"
	case "phone":
		return "phones"
	default:
		if category == "" {
			return "options"
		}
		return category
	}
}
