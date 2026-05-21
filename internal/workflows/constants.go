package workflows

const (
	WorkflowRiskCustomerRecovery       = "risk_customer_recovery"
	WorkflowLapsedCustomerReactivation = "lapsed_customer_reactivation"
	WorkflowActiveCustomerUpsell       = "active_customer_upsell"
	WorkflowAfterSaleCheckin           = "after_sale_checkin"
	WorkflowRepairServiceFollowup      = "repair_service_followup"
	WorkflowInboundInterestHandoff     = "inbound_interest_handoff"
	WorkflowOptOut                     = "opt_out"
	WorkflowDeliveryStatusLogging      = "delivery_status_logging"
	WorkflowProductRecommendation      = "product_recommendation_request"
	WorkflowSalespersonAssignment      = "salesperson_assignment"

	workflowNewCustomerWelcome = "new_customer_welcome"
	workflowVIPAssistance      = "vip_customer_assistance"
)

const (
	DirectionOutbound = "outbound"
	DirectionInbound  = "inbound"
)
