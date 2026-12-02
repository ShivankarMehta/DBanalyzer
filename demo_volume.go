package main

// Each example adds 10,000 activity records to its small hand-written fixture.
// The same sequence is reused within a fixture and disappears before inspection.
const demoSequenceSQL = `
 CREATE TEMP TABLE demo_sequence (n INTEGER PRIMARY KEY);
 WITH RECURSIVE sequence(n) AS (
   SELECT 1 UNION ALL SELECT n+1 FROM sequence WHERE n<10000
 )
 INSERT INTO demo_sequence SELECT n FROM sequence;`

const storeVolumeSQL = `
 INSERT INTO customers SELECT n+3, printf('Customer %03d', n) FROM demo_sequence WHERE n<=250;
 INSERT INTO products
 SELECT n+3, printf('%s %02d', CASE n%4 WHEN 0 THEN 'Planner' WHEN 1 THEN 'Marker'
   WHEN 2 THEN 'Sketchbook' ELSE 'Divider' END,n), 175+(n*137)%2400
 FROM demo_sequence WHERE n<=32;
 INSERT INTO orders
 SELECT n+4, 1+(n*47+(n/19))%253, date('2026-01-04', printf('+%d days',(n*17+n/43)%365))
 FROM demo_sequence;
 INSERT INTO order_items
 SELECT n+4, 1+(n*13+n/11)%35, 1+(n*7+n/9)%12 FROM demo_sequence;
 INSERT INTO order_items
 SELECT n+4, 1+(n*13+n/11+11)%35, 1+(n*3+n/8)%6 FROM demo_sequence WHERE n%3=0;`

const inventoryVolumeSQL = `
 INSERT INTO stock_items
 SELECT printf('SKU-%03d',n), printf('Inventory item %03d',n),
   CASE n%3 WHEN 0 THEN 'Hardware' WHEN 1 THEN 'Fixtures' ELSE 'Supplies' END
 FROM demo_sequence WHERE n<=150;
 INSERT INTO inventory_movements
 SELECT n+6, printf('SKU-%03d',1+(n*19+n/7)%150),
   CASE (n*7+n/11)%3 WHEN 0 THEN 'N' WHEN 1 THEN 'E' ELSE 'W' END,
   CASE (n+n/11)%5 WHEN 0 THEN 'in' WHEN 1 THEN 'in' ELSE 'out' END,
   1+(n*17+n/13)%96, date('2026-01-10',printf('+%d days',(n*23+n/7)%365))
 FROM demo_sequence;`

const subscriptionVolumeSQL = `
 INSERT INTO accounts
 SELECT n+3, printf('Account %03d',n), CASE n%4 WHEN 0 THEN 'East' WHEN 1 THEN 'West'
   WHEN 2 THEN 'North' ELSE 'South' END
 FROM demo_sequence WHERE n<=400;
 INSERT INTO subscriptions
 SELECT n+3,n+3,CASE n%3 WHEN 0 THEN 'team' ELSE 'starter' END,
   date('2026-01-01',printf('+%d days',n%60))
 FROM demo_sequence WHERE n<=400;
 INSERT INTO invoices
 SELECT n+6, 4+(n-1)%400, strftime('%Y-%m','2026-04-01',printf('+%d months',(n-1)/400)),
   p.monthly_cents - CASE WHEN n%11=0 THEN 200 ELSE 0 END
 FROM demo_sequence JOIN subscriptions AS s ON s.id=4+(n-1)%400
 JOIN plans AS p ON p.code=s.plan_code;`

const eventVolumeSQL = `
 INSERT INTO events
 SELECT printf('evt-%05d',n+7),
   CASE (n*13+n/17)%8 WHEN 0 THEN 'export' WHEN 1 THEN 'search' WHEN 2 THEN 'search' ELSE 'view' END,
   CASE WHEN n%37=0 THEN NULL ELSE 70+(n*29+n/13)%1450 END,
   CASE (n+n/7)%3 WHEN 0 THEN 'Windows' WHEN 1 THEN 'Android' ELSE 'iOS' END
 FROM demo_sequence;`
