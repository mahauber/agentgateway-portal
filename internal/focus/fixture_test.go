package focus

import "time"

func fixtureRows() []Row {
	day := time.Date(2026, time.November, 2, 0, 0, 0, 0, time.UTC)
	row := func(cost, quantity, sku, details, tags, resource string) Row {
		principal, requester := "agent:it-helpdesk", `[{"key": "Principal", "value": {"Name": "it-helpdesk", "Type": "Agent"}}]`

		return Row{
			PrincipalID: &principal, RequesterDetails: &requester,
			SubAccountID: "default", SubAccountName: "default", SubAccountType: "Gateway",
			BilledCost: cost, BillingAccountID: "agentgateway", BillingAccountName: "agentgateway", BillingCurrency: "EUR",
			BillingPeriodEnd:   time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC),
			BillingPeriodStart: time.Date(2026, time.November, 1, 0, 0, 0, 0, time.UTC), ChargeCategory: "Usage",
			ChargeDescription: "Input tokens of " + resource, ChargeFrequency: "Usage-Based", ChargePeriodEnd: day.AddDate(0, 0, 1),
			ChargePeriodStart: day, ConsumedQuantity: quantity, ConsumedUnit: "Tokens", ContractedCost: cost, EffectiveCost: cost,
			HostProviderName: "agentgateway", InvoiceIssuerName: "agentgateway", ListCost: cost, PricingQuantity: quantity,
			PricingUnit: "Tokens", ResourceID: resource, ResourceName: resource, ResourceType: "Model",
			ServiceCategory: "AI and Machine Learning", ServiceName: "agentgateway", ServiceProviderName: "agentgateway",
			ServiceSubcategory: "Generative AI", SkuID: sku, SkuMeter: "Input Tokens", SkuPriceDetails: details,
			SkuPriceID: sku, Tags: tags,
		}
	}

	return []Row{
		row("0.0031460", "2734", "spark-base/input", `{"x_ModelId": "spark-base", "x_TokenDirection": "Input", "x_TokenCacheAction": "Uncached"}`,
			`{"agentgateway/caller": "it-helpdesk", "agentgateway/client": "agent", "agentgateway/caller_kind": "agent"}`, "spark-base"),
		row("0", "312", "spark-base/output", `{"x_ModelId": "spark-base", "x_TokenDirection": "Output"}`,
			`{"agentgateway/caller": "it-helpdesk", "agentgateway/client": "agent", "agentgateway/caller_kind": "agent"}`, "spark-base"),
		row("0.000000000000000000000000000001", "10", "=x/input", `{"x_ModelId": "=x", "x_TokenDirection": "Input", "x_TokenCacheAction": "Uncached"}`,
			`{"agentgateway/caller": "=cmd", "agentgateway/client": "openai", "agentgateway/caller_kind": "virtual_key", "agentgateway/cost_center": "+CC"}`, "@model"),
	}
}

func seqOf(rows []Row, err error) func(func(Row, error) bool) {
	return func(yield func(Row, error) bool) {
		for _, r := range rows {
			if !yield(r, nil) {
				return
			}
		}

		if err != nil {
			yield(Row{}, err)
		}
	}
}
