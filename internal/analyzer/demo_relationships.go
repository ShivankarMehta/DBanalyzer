package analyzer

// These fixtures are appended after the original activity rows so existing reports
// retain their counts and table contracts.
const storeRelationshipsSQL = `
 CREATE TABLE customer_contacts (
   customer_id INTEGER PRIMARY KEY REFERENCES customers(id),
   email TEXT, contact_opt_in INTEGER NOT NULL CHECK(contact_opt_in IN (0,1))
 );
 CREATE INDEX customer_contacts_email ON customer_contacts(email);
 INSERT INTO customer_contacts
 SELECT id, CASE WHEN id%17=0 THEN NULL WHEN id%29=0 THEN 'shared@example.test'
   ELSE printf('customer-%03d@example.test',id) END, id%3<>0 FROM customers;

 CREATE TABLE categories (
   id INTEGER PRIMARY KEY, parent_id INTEGER REFERENCES categories(id), name TEXT NOT NULL UNIQUE,
   CHECK(id<>parent_id)
 );
 INSERT INTO categories VALUES (1,NULL,'Office supplies'),(2,1,'Paper goods'),(3,1,'Writing tools'),
   (4,2,'Notebooks'),(5,2,'Planners'),(6,3,'Pens and markers');
 CREATE TABLE product_categories (
   product_id INTEGER NOT NULL REFERENCES products(id),
   category_id INTEGER NOT NULL REFERENCES categories(id), PRIMARY KEY(product_id,category_id)
 ) WITHOUT ROWID;
 INSERT INTO product_categories SELECT id,4+id%3 FROM products;
 INSERT INTO product_categories SELECT id,1 FROM products WHERE id%5=0;

 CREATE TABLE order_payments (
   id INTEGER PRIMARY KEY, order_id INTEGER NOT NULL REFERENCES orders(id), installment INTEGER NOT NULL,
   method TEXT NOT NULL CHECK(method IN ('card','bank_transfer','wallet')),
   status TEXT NOT NULL CHECK(status IN ('settled','pending','failed')),
   amount_cents INTEGER NOT NULL CHECK(amount_cents>0), paid_at TEXT,
   CHECK((status='settled')=(paid_at IS NOT NULL)), UNIQUE(order_id,installment)
 );
 INSERT INTO order_payments
 SELECT t.order_id*2, t.order_id, 1, CASE t.order_id%3 WHEN 0 THEN 'card' WHEN 1 THEN 'bank_transfer' ELSE 'wallet' END,
   CASE WHEN t.order_id%47=0 THEN 'failed' WHEN t.order_id%19=0 THEN 'pending' ELSE 'settled' END,
   CASE WHEN t.order_id%7=0 THEN t.total_cents/2 ELSE t.total_cents END,
   CASE WHEN t.order_id%47<>0 AND t.order_id%19<>0 THEN o.placed_at END
 FROM order_totals t JOIN orders o ON o.id=t.order_id;
 INSERT INTO order_payments
 SELECT t.order_id*2+1,t.order_id,2,'card','pending',t.total_cents-t.total_cents/2,NULL
 FROM order_totals t WHERE t.order_id%7=0;
 CREATE INDEX order_payments_status ON order_payments(status,paid_at);

 CREATE TABLE order_shipments (
   id INTEGER PRIMARY KEY, order_id INTEGER NOT NULL REFERENCES orders(id),
   carrier TEXT NOT NULL, tracking_reference TEXT UNIQUE, shipped_on TEXT, delivered_on TEXT,
   CHECK(delivered_on IS NULL OR (shipped_on IS NOT NULL AND delivered_on>=shipped_on))
 );
 INSERT INTO order_shipments
 SELECT id,id,CASE id%3 WHEN 0 THEN 'Parcel North' WHEN 1 THEN 'Metro Freight' ELSE 'Express Postal' END,
   CASE WHEN id%13<>0 THEN printf('SHIP-%05d',id) END,
   CASE WHEN id%13<>0 THEN date(placed_at,'+1 day') END,
   CASE WHEN id%13<>0 AND id%11<>0 THEN date(placed_at,printf('+%d days',2+id%5)) END
 FROM orders WHERE id%47<>0;
 CREATE INDEX order_shipments_order ON order_shipments(order_id);

 CREATE TABLE order_returns (
   id INTEGER PRIMARY KEY, order_id INTEGER NOT NULL, product_id INTEGER NOT NULL,
   quantity INTEGER NOT NULL CHECK(quantity>0), requested_on TEXT NOT NULL,
   reason TEXT NOT NULL CHECK(reason IN ('damaged','incorrect','changed_mind')),
   status TEXT NOT NULL CHECK(status IN ('requested','received','refunded')),
   FOREIGN KEY(order_id,product_id) REFERENCES order_items(order_id,product_id)
 );
 INSERT INTO order_returns
 SELECT row_number() OVER (ORDER BY i.order_id,i.product_id),i.order_id,i.product_id,1,date(s.delivered_on,'+3 days'),
   CASE i.product_id%3 WHEN 0 THEN 'damaged' WHEN 1 THEN 'incorrect' ELSE 'changed_mind' END,
   CASE i.order_id%3 WHEN 0 THEN 'requested' WHEN 1 THEN 'received' ELSE 'refunded' END
 FROM order_items i JOIN order_shipments s ON s.order_id=i.order_id
 WHERE i.order_id%23=0 AND s.delivered_on IS NOT NULL;
 CREATE INDEX order_returns_line ON order_returns(order_id,product_id);
 CREATE VIEW order_payment_summary AS
 SELECT o.id AS order_id, o.customer_id, t.total_cents,
   COALESCE(SUM(CASE WHEN p.status='settled' THEN p.amount_cents END),0) AS settled_cents, o.placed_at
 FROM orders o JOIN order_totals t ON t.order_id=o.id LEFT JOIN order_payments p ON p.order_id=o.id
 GROUP BY o.id,o.customer_id,t.total_cents,o.placed_at;
`

const inventoryRelationshipsSQL = `
 CREATE TABLE suppliers (id INTEGER PRIMARY KEY, name TEXT NOT NULL UNIQUE, lead_days INTEGER NOT NULL CHECK(lead_days>0));
 INSERT INTO suppliers SELECT n,printf('Supplier %02d',n),2+n%12 FROM demo_sequence WHERE n<=24;
 CREATE TABLE supplier_items (
   supplier_id INTEGER NOT NULL REFERENCES suppliers(id), sku TEXT NOT NULL REFERENCES stock_items(sku),
   supplier_sku TEXT NOT NULL, unit_cost_cents INTEGER NOT NULL CHECK(unit_cost_cents>0),
   PRIMARY KEY(supplier_id,sku), UNIQUE(supplier_id,supplier_sku)
 ) WITHOUT ROWID;
 INSERT INTO supplier_items
 SELECT s.id,i.sku,printf('S%02d-%s',s.id,i.sku),100+(length(i.name)*31+s.id*27)%2500
 FROM suppliers s CROSS JOIN stock_items i WHERE (s.id+length(i.sku)+unicode(substr(i.sku,-1)))%4=0;
 CREATE INDEX supplier_items_stock ON supplier_items(sku);

 CREATE TABLE warehouse_bins (
   warehouse_code TEXT NOT NULL REFERENCES warehouses(code), bin_code TEXT NOT NULL,
   capacity INTEGER NOT NULL CHECK(capacity>0), PRIMARY KEY(warehouse_code,bin_code)
 ) WITHOUT ROWID;
 INSERT INTO warehouse_bins
 SELECT w.code, printf('BIN-%02d',n), 100+n*10 FROM warehouses w CROSS JOIN demo_sequence WHERE n<=12;
 CREATE TABLE bin_stock (
   warehouse_code TEXT NOT NULL, bin_code TEXT NOT NULL, sku TEXT NOT NULL REFERENCES stock_items(sku),
   units INTEGER NOT NULL CHECK(units>=0), last_counted_on TEXT,
   PRIMARY KEY(warehouse_code,bin_code,sku),
   FOREIGN KEY(warehouse_code,bin_code) REFERENCES warehouse_bins(warehouse_code,bin_code)
 ) WITHOUT ROWID;
 INSERT INTO bin_stock
 SELECT b.warehouse_code,b.bin_code,i.sku,(unicode(substr(i.sku,-1))*13+unicode(b.warehouse_code))%75,
   CASE WHEN (unicode(substr(i.sku,-1))+unicode(b.warehouse_code))%7<>0 THEN '2026-06-01' END
 FROM warehouse_bins b CROSS JOIN stock_items i
 WHERE b.bin_code=printf('BIN-%02d',1+unicode(substr(i.sku,-1))%12);

 CREATE TABLE purchase_orders (
   id INTEGER PRIMARY KEY, supplier_id INTEGER NOT NULL REFERENCES suppliers(id),
   warehouse_code TEXT NOT NULL REFERENCES warehouses(code), ordered_on TEXT NOT NULL,
   status TEXT NOT NULL CHECK(status IN ('draft','ordered','received','cancelled')),
   UNIQUE(id,supplier_id)
 );
 INSERT INTO purchase_orders
 SELECT n,1+(n-1)%24,CASE n%3 WHEN 0 THEN 'N' WHEN 1 THEN 'E' ELSE 'W' END,date('2026-01-01',printf('+%d days',n%180)),
   CASE n%11 WHEN 0 THEN 'draft' WHEN 1 THEN 'cancelled' WHEN 2 THEN 'ordered' ELSE 'received' END
 FROM demo_sequence WHERE n<=1800;
 CREATE TABLE purchase_order_lines (
   order_id INTEGER NOT NULL, supplier_id INTEGER NOT NULL, sku TEXT NOT NULL,
   ordered_units INTEGER NOT NULL CHECK(ordered_units>0), received_units INTEGER NOT NULL,
   PRIMARY KEY(order_id,sku),
   CHECK(received_units BETWEEN 0 AND ordered_units),
   FOREIGN KEY(order_id,supplier_id) REFERENCES purchase_orders(id,supplier_id),
   FOREIGN KEY(supplier_id,sku) REFERENCES supplier_items(supplier_id,sku)
 ) WITHOUT ROWID;
 INSERT INTO purchase_order_lines
 SELECT p.id,p.supplier_id,i.sku,12+(p.id*3+unicode(substr(i.sku,-1)))%84,
   CASE WHEN p.status='received' THEN 12+(p.id*3+unicode(substr(i.sku,-1)))%84 ELSE 0 END
 FROM purchase_orders p JOIN supplier_items i ON i.supplier_id=p.supplier_id
 WHERE (length(i.sku)+unicode(substr(i.sku,-1))+p.id)%7=0;
 CREATE VIEW warehouse_stock_summary AS
 SELECT warehouse_code,sku,SUM(units) AS on_hand FROM bin_stock GROUP BY warehouse_code,sku;
`

const subscriptionRelationshipsSQL = `
 CREATE TABLE account_members (
   id INTEGER PRIMARY KEY, account_id INTEGER NOT NULL REFERENCES accounts(id),
   email TEXT NOT NULL, role TEXT NOT NULL CHECK(role IN ('owner','analyst','viewer')),
   invited_on TEXT NOT NULL, accepted_on TEXT, UNIQUE(account_id,email)
 );
 INSERT INTO account_members
 SELECT a.id*10+n,a.id,printf('member-%03d-%d@example.test',a.id,n),
   CASE n WHEN 1 THEN 'owner' WHEN 2 THEN 'analyst' ELSE 'viewer' END,
   '2026-01-01',CASE WHEN n=1 OR (a.id+n)%8<>0 THEN '2026-01-03' END
 FROM accounts a CROSS JOIN demo_sequence WHERE n<=2+a.id%5;
 CREATE INDEX account_members_role ON account_members(account_id,role);

 CREATE TABLE subscription_events (
   subscription_id INTEGER NOT NULL REFERENCES subscriptions(id), sequence INTEGER NOT NULL,
   event_type TEXT NOT NULL CHECK(event_type IN ('started','renewed','upgraded','paused','resumed')),
   occurred_on TEXT NOT NULL, replacement_plan TEXT REFERENCES plans(code),
   PRIMARY KEY(subscription_id,sequence), CHECK((event_type='upgraded')=(replacement_plan IS NOT NULL))
 ) WITHOUT ROWID;
 INSERT INTO subscription_events
 SELECT id,1,'started',started_on,NULL FROM subscriptions;
 INSERT INTO subscription_events
 SELECT id,2,CASE WHEN id%5=0 THEN 'upgraded' ELSE 'renewed' END,date(started_on,'+30 days'),
   CASE WHEN id%5=0 THEN CASE plan_code WHEN 'starter' THEN 'team' ELSE 'starter' END END
 FROM subscriptions;
 INSERT INTO subscription_events
 SELECT id,3,'paused',date(started_on,'+45 days'),NULL FROM subscriptions WHERE id%9=0;
 INSERT INTO subscription_events
 SELECT id,4,'resumed',date(started_on,'+52 days'),NULL FROM subscriptions WHERE id%18=0;

 CREATE TABLE invoice_payments (
   id INTEGER PRIMARY KEY, invoice_id INTEGER NOT NULL REFERENCES invoices(id),
   amount_cents INTEGER NOT NULL CHECK(amount_cents>0),
   status TEXT NOT NULL CHECK(status IN ('paid','pending','failed')), paid_on TEXT,
   CHECK((status='paid')=(paid_on IS NOT NULL))
 );
 INSERT INTO invoice_payments
 SELECT id,id,CASE WHEN id%7=0 THEN amount_cents/2 ELSE amount_cents END,
   CASE WHEN id%17=0 THEN 'failed' WHEN id%11=0 THEN 'pending' ELSE 'paid' END,
   CASE WHEN id%17<>0 AND id%11<>0 THEN date(billing_month||'-01',printf('+%d days',2+id%16)) END
 FROM invoices;
 CREATE INDEX invoice_payments_invoice ON invoice_payments(invoice_id,status);
 CREATE TABLE invoice_credits (
   id INTEGER PRIMARY KEY, invoice_id INTEGER NOT NULL REFERENCES invoices(id),
   reason TEXT NOT NULL, amount_cents INTEGER NOT NULL CHECK(amount_cents>0), issued_on TEXT NOT NULL
 );
 INSERT INTO invoice_credits SELECT id,id,'Service adjustment',200,date(billing_month||'-01','+15 days')
 FROM invoices WHERE id%37=0;
 CREATE INDEX invoice_credits_invoice ON invoice_credits(invoice_id);
 CREATE VIEW invoice_balances AS
 SELECT i.id AS invoice_id,i.subscription_id,i.amount_cents,
   i.amount_cents-COALESCE(p.paid_cents,0)-COALESCE(c.credit_cents,0) AS balance_cents
 FROM invoices i
 LEFT JOIN (SELECT invoice_id,SUM(amount_cents) AS paid_cents FROM invoice_payments WHERE status='paid' GROUP BY invoice_id) p ON p.invoice_id=i.id
 LEFT JOIN (SELECT invoice_id,SUM(amount_cents) AS credit_cents FROM invoice_credits GROUP BY invoice_id) c ON c.invoice_id=i.id;
`
