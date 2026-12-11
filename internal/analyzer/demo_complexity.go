package analyzer

// Extra schema layered on after the volume + relationship seeds. Keeps the
// original ~10k activity-row contracts while adding demo-friendly joins,
// segments, channels, and known-answer views for accurate testing.

const storeComplexitySQL = `
 CREATE TABLE sales_regions (
   code TEXT PRIMARY KEY, name TEXT NOT NULL, timezone TEXT NOT NULL
 );
 INSERT INTO sales_regions VALUES
   ('NE','Northeast','America/New_York'),('MW','Midwest','America/Chicago'),
   ('SO','South','America/Chicago'),('WE','West','America/Los_Angeles'),
   ('CA','Canada','America/Toronto'),('EU','Europe','Europe/Berlin');

 CREATE TABLE customer_profiles (
   customer_id INTEGER PRIMARY KEY REFERENCES customers(id),
   region_code TEXT NOT NULL REFERENCES sales_regions(code),
   segment TEXT NOT NULL CHECK(segment IN ('enterprise','mid_market','smb','consumer')),
   industry TEXT NOT NULL, account_manager TEXT, lifetime_orders INTEGER NOT NULL DEFAULT 0,
   credit_limit_cents INTEGER NOT NULL CHECK(credit_limit_cents>=0)
 );
 INSERT INTO customer_profiles
 SELECT c.id,
   CASE c.id%6 WHEN 0 THEN 'NE' WHEN 1 THEN 'MW' WHEN 2 THEN 'SO' WHEN 3 THEN 'WE' WHEN 4 THEN 'CA' ELSE 'EU' END,
   CASE WHEN c.id<=3 OR c.id%23=0 THEN 'enterprise' WHEN c.id%7=0 THEN 'mid_market'
     WHEN c.id%3=0 THEN 'smb' ELSE 'consumer' END,
   CASE c.id%8 WHEN 0 THEN 'Education' WHEN 1 THEN 'Healthcare' WHEN 2 THEN 'Retail'
     WHEN 3 THEN 'Technology' WHEN 4 THEN 'Manufacturing' WHEN 5 THEN 'Finance'
     WHEN 6 THEN 'Government' ELSE 'Professional services' END,
   CASE WHEN c.id%11=0 THEN NULL ELSE printf('AM-%02d',1+c.id%18) END,
   (SELECT COUNT(*) FROM orders o WHERE o.customer_id=c.id),
   CASE WHEN c.id%23=0 THEN 2500000 WHEN c.id%7=0 THEN 750000 ELSE 150000+c.id*120 END
 FROM customers c;

 CREATE TABLE sales_channels (
   code TEXT PRIMARY KEY, label TEXT NOT NULL, digital INTEGER NOT NULL CHECK(digital IN (0,1))
 );
 INSERT INTO sales_channels VALUES
   ('web','Web storefront',1),('mobile','Mobile app',1),('partner','Partner portal',1),
   ('field','Field sales',0),('phone','Inside sales',0);

 CREATE TABLE order_channels (
   order_id INTEGER PRIMARY KEY REFERENCES orders(id),
   channel_code TEXT NOT NULL REFERENCES sales_channels(code),
   campaign TEXT
 );
 INSERT INTO order_channels
 SELECT o.id,
   CASE o.id%5 WHEN 0 THEN 'web' WHEN 1 THEN 'mobile' WHEN 2 THEN 'partner' WHEN 3 THEN 'field' ELSE 'phone' END,
   CASE WHEN o.id%9=0 THEN printf('SPRING-%02d',1+o.id%6)
     WHEN o.id%15=0 THEN printf('BACK2SCHOOL-%02d',1+o.id%4)
     WHEN o.id%21=0 THEN 'HOLIDAY-2026' END
 FROM orders o;

 CREATE TABLE promotions (
   code TEXT PRIMARY KEY, name TEXT NOT NULL, discount_bps INTEGER NOT NULL CHECK(discount_bps BETWEEN 1 AND 5000),
   starts_on TEXT NOT NULL, ends_on TEXT NOT NULL, CHECK(ends_on>=starts_on)
 );
 INSERT INTO promotions VALUES
   ('WELCOME10','Welcome 10%',1000,'2026-01-01','2026-12-31'),
   ('BULK15','Bulk office 15%',1500,'2026-03-01','2026-09-30'),
   ('HOLIDAY20','Holiday 20%',2000,'2026-11-01','2026-12-31'),
   ('LOYAL5','Loyalty 5%',500,'2026-01-01','2026-12-31');

 CREATE TABLE order_promotions (
   order_id INTEGER NOT NULL REFERENCES orders(id), promo_code TEXT NOT NULL REFERENCES promotions(code),
   PRIMARY KEY(order_id,promo_code)
 ) WITHOUT ROWID;
 INSERT INTO order_promotions
 SELECT o.id, CASE WHEN o.id%21=0 THEN 'HOLIDAY20' WHEN o.id%9=0 THEN 'WELCOME10'
   WHEN o.id%15=0 THEN 'BULK15' ELSE 'LOYAL5' END
 FROM orders o WHERE o.id%6=0;

 CREATE TABLE product_reviews (
   id INTEGER PRIMARY KEY, product_id INTEGER NOT NULL REFERENCES products(id),
   customer_id INTEGER NOT NULL REFERENCES customers(id),
   rating INTEGER NOT NULL CHECK(rating BETWEEN 1 AND 5),
   reviewed_on TEXT NOT NULL, title TEXT NOT NULL
 );
 INSERT INTO product_reviews
 SELECT row_number() OVER (ORDER BY p.id,c.id), p.id, c.id, 1+(p.id*3+c.id*5)%5,
   date('2026-02-01', printf('+%d days',(p.id*11+c.id*3)%280)),
   printf('Review %d for product %d', c.id, p.id)
 FROM products p JOIN customers c ON (p.id+c.id)%17=0
 WHERE c.id<=120 AND p.id<=35;

 CREATE VIEW customer_order_counts AS
 SELECT c.id AS customer_id, c.name AS customer_name, p.segment, p.region_code,
   COUNT(o.id) AS order_count, COALESCE(SUM(t.total_cents),0) AS revenue_cents
 FROM customers c
 JOIN customer_profiles p ON p.customer_id=c.id
 LEFT JOIN orders o ON o.customer_id=c.id
 LEFT JOIN order_totals t ON t.order_id=o.id
 GROUP BY c.id,c.name,p.segment,p.region_code;

 CREATE VIEW revenue_by_region AS
 SELECT p.region_code, r.name AS region_name, COUNT(DISTINCT o.id) AS orders,
   SUM(t.total_cents) AS revenue_cents
 FROM customer_profiles p
 JOIN sales_regions r ON r.code=p.region_code
 JOIN orders o ON o.customer_id=p.customer_id
 JOIN order_totals t ON t.order_id=o.id
 GROUP BY p.region_code,r.name;

 CREATE VIEW monthly_channel_revenue AS
 SELECT strftime('%Y-%m', o.placed_at) AS billing_month, ch.label AS channel,
   COUNT(*) AS orders, SUM(t.total_cents) AS revenue_cents
 FROM orders o
 JOIN order_channels oc ON oc.order_id=o.id
 JOIN sales_channels ch ON ch.code=oc.channel_code
 JOIN order_totals t ON t.order_id=o.id
 GROUP BY 1,2;

 CREATE VIEW category_unit_sales AS
 SELECT cat.name AS category, SUM(i.quantity) AS units, SUM(i.quantity*pr.price_cents) AS revenue_cents
 FROM order_items i
 JOIN products pr ON pr.id=i.product_id
 JOIN product_categories pc ON pc.product_id=pr.id
 JOIN categories cat ON cat.id=pc.category_id
 GROUP BY cat.name;
`

const inventoryComplexitySQL = `
 CREATE TABLE inventory_lots (
   id INTEGER PRIMARY KEY, sku TEXT NOT NULL REFERENCES stock_items(sku),
   warehouse_code TEXT NOT NULL REFERENCES warehouses(code),
   lot_code TEXT NOT NULL, manufactured_on TEXT NOT NULL, expires_on TEXT,
   units INTEGER NOT NULL CHECK(units>=0), UNIQUE(warehouse_code,lot_code)
 );
 INSERT INTO inventory_lots
 SELECT row_number() OVER (ORDER BY i.sku,w.code), i.sku, w.code,
   printf('LOT-%s-%s',w.code,i.sku),
   date('2025-06-01',printf('+%d days',(unicode(substr(i.sku,-1))+unicode(w.code))%200)),
   CASE WHEN i.category='Supplies' THEN date('2027-01-01',printf('+%d days',unicode(substr(i.sku,-1))%90)) END,
   20+(unicode(substr(i.sku,-1))*7+unicode(w.code)*3)%400
 FROM stock_items i CROSS JOIN warehouses w
 WHERE (unicode(substr(i.sku,-1))+unicode(w.code))%4=0;

 CREATE TABLE stockout_events (
   id INTEGER PRIMARY KEY, sku TEXT NOT NULL REFERENCES stock_items(sku),
   warehouse_code TEXT NOT NULL REFERENCES warehouses(code),
   detected_on TEXT NOT NULL, days_to_recover INTEGER CHECK(days_to_recover IS NULL OR days_to_recover>=0)
 );
 INSERT INTO stockout_events
 SELECT row_number() OVER (ORDER BY m.id), m.sku, m.warehouse_code, m.movement_date,
   CASE WHEN m.id%3=0 THEN NULL ELSE 1+m.id%14 END
 FROM inventory_movements m WHERE m.direction='out' AND m.quantity>=80 AND m.id%29=0;

 CREATE VIEW abc_sku_velocity AS
 SELECT sku, SUM(CASE WHEN direction='out' THEN quantity ELSE 0 END) AS units_out,
   SUM(CASE WHEN direction='in' THEN quantity ELSE 0 END) AS units_in,
   COUNT(*) AS movements
 FROM inventory_movements GROUP BY sku;

 CREATE VIEW warehouse_fill_rate AS
 SELECT p.warehouse_code,
   COUNT(*) AS purchase_lines,
   SUM(CASE WHEN l.received_units=l.ordered_units THEN 1 ELSE 0 END) AS fully_received_lines,
   ROUND(100.0*SUM(CASE WHEN l.received_units=l.ordered_units THEN 1 ELSE 0 END)/COUNT(*),1) AS fill_rate_pct
 FROM purchase_order_lines l
 JOIN purchase_orders p ON p.id=l.order_id
 GROUP BY p.warehouse_code;
`

const subscriptionComplexitySQL = `
 CREATE TABLE billing_addresses (
   account_id INTEGER PRIMARY KEY REFERENCES accounts(id),
   country TEXT NOT NULL, state TEXT, city TEXT NOT NULL, postal_code TEXT NOT NULL
 );
 INSERT INTO billing_addresses
 SELECT id,
   CASE id%5 WHEN 0 THEN 'US' WHEN 1 THEN 'CA' WHEN 2 THEN 'GB' WHEN 3 THEN 'DE' ELSE 'AU' END,
   CASE id%5 WHEN 0 THEN CASE id%4 WHEN 0 THEN 'NY' WHEN 1 THEN 'CA' WHEN 2 THEN 'TX' ELSE 'IL' END
     WHEN 1 THEN CASE id%2 WHEN 0 THEN 'ON' ELSE 'BC' END END,
   printf('City %03d',id), printf('%05d',10000+id%90000)
 FROM accounts;

 CREATE TABLE usage_meters (
   id INTEGER PRIMARY KEY, subscription_id INTEGER NOT NULL REFERENCES subscriptions(id),
   metric TEXT NOT NULL CHECK(metric IN ('seats','api_calls','storage_gb')),
   quantity REAL NOT NULL CHECK(quantity>=0), recorded_on TEXT NOT NULL
 );
 INSERT INTO usage_meters
 SELECT row_number() OVER (ORDER BY s.id,n), s.id,
   CASE n%3 WHEN 0 THEN 'seats' WHEN 1 THEN 'api_calls' ELSE 'storage_gb' END,
   CASE n%3 WHEN 0 THEN 3+(s.id%40) WHEN 1 THEN 1000+(s.id*97+n*13)%50000 ELSE 5+(s.id%200)+n*0.25 END,
   date(s.started_on, printf('+%d days',n*7))
 FROM subscriptions s CROSS JOIN demo_sequence WHERE n<=6;

 CREATE TABLE churn_signals (
   subscription_id INTEGER PRIMARY KEY REFERENCES subscriptions(id),
   risk_score INTEGER NOT NULL CHECK(risk_score BETWEEN 0 AND 100),
   reason TEXT, flagged_on TEXT NOT NULL
 );
 INSERT INTO churn_signals
 SELECT id, 20+(id*13)%80,
   CASE id%4 WHEN 0 THEN 'payment_failures' WHEN 1 THEN 'usage_drop' WHEN 2 THEN 'support_tickets' ELSE 'competitor_mention' END,
   date(started_on,'+40 days')
 FROM subscriptions WHERE id%7=0;

 CREATE VIEW mrr_by_plan AS
 SELECT s.plan_code, COUNT(*) AS active_subscriptions, SUM(p.monthly_cents) AS mrr_cents
 FROM subscriptions s JOIN plans p ON p.code=s.plan_code
 WHERE NOT EXISTS (
   SELECT 1 FROM subscription_events e WHERE e.subscription_id=s.id AND e.event_type='paused'
     AND NOT EXISTS (
       SELECT 1 FROM subscription_events r WHERE r.subscription_id=s.id AND r.event_type='resumed'
         AND r.sequence>e.sequence))
 GROUP BY s.plan_code;

 CREATE VIEW cohort_retention AS
 SELECT strftime('%Y-%m', started_on) AS cohort_month, COUNT(*) AS started,
   SUM(CASE WHEN EXISTS (
     SELECT 1 FROM subscription_events e WHERE e.subscription_id=subscriptions.id AND e.event_type='renewed'
   ) THEN 1 ELSE 0 END) AS renewed
 FROM subscriptions GROUP BY 1;
`

const eventComplexitySQL = `
 CREATE TABLE event_sessions (
   session_id TEXT PRIMARY KEY, started_on TEXT NOT NULL, device_os TEXT NOT NULL,
   country TEXT NOT NULL, app_version TEXT NOT NULL
 );
 INSERT INTO event_sessions
 SELECT printf('sess-%05d',1+(n-1)%2500),
   date('2026-01-01',printf('+%d days',(n*11)%360)),
   CASE n%3 WHEN 0 THEN 'Windows' WHEN 1 THEN 'Android' ELSE 'iOS' END,
   CASE n%6 WHEN 0 THEN 'US' WHEN 1 THEN 'CA' WHEN 2 THEN 'GB' WHEN 3 THEN 'DE' WHEN 4 THEN 'JP' ELSE 'AU' END,
   printf('2.%d.%d',1+n%3,n%10)
 FROM demo_sequence WHERE n<=2500;

 CREATE VIEW event_funnel AS
 SELECT event_type, COUNT(*) AS events,
   COUNT(DISTINCT CASE WHEN duration_ms IS NOT NULL THEN _id END) AS timed_events,
   ROUND(AVG(duration_ms),1) AS avg_duration_ms
 FROM events GROUP BY event_type;

 CREATE VIEW events_by_country AS
 SELECT "geo.country" AS country, event_type, COUNT(*) AS events
 FROM events WHERE "geo.country" IS NOT NULL GROUP BY 1,2;
`
