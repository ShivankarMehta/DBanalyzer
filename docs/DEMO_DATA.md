# Complex synthetic demo data

Built-in engines (`demo`, `demo-mysql`, `demo-postgresql`, `demo-mongodb`) keep their ~10k activity-row contracts and add richer entities for accurate demos and SQL/AI tests.

## Store (`demo`)

- Named customers (industry-style accounts) with **profiles**: region, segment, industry, credit limit
- **Channels**, **promotions**, **reviews**, payments/shipments/returns (existing)
- Seasonal order clustering (back-to-school + holiday) and whale accounts for clear “top customer” answers
- Views: `customer_order_counts`, `revenue_by_region`, `monthly_channel_revenue`, `category_unit_sales`

## Inventory (`demo-mysql`)

- Richer SKU naming, **lots**, **stockouts**, `abc_sku_velocity`, `warehouse_fill_rate`

## Subscriptions (`demo-postgresql`)

- Named accounts, **enterprise/trial** plans, **usage meters**, **churn signals**, billing addresses
- Views: `mrr_by_plan`, `cohort_retention`

## Events (`demo-mongodb`)

- Nested device/geo fields, sessions, SKUs, purchase revenue; funnel and country rollups

## Accuracy checks

`go test -count=1 -run 'TestBuiltInDemo|TestComplex|TestStoreDemoContains' ./internal/analyzer`
