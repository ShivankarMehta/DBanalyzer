package analyzer

// Each example adds 10,000 activity records to its small hand-written fixture.
// The same sequence is reused within a fixture and disappears before inspection.
const demoSequenceSQL = `
 CREATE TEMP TABLE demo_sequence (n INTEGER PRIMARY KEY);
 WITH RECURSIVE sequence(n) AS (
   SELECT 1 UNION ALL SELECT n+1 FROM sequence WHERE n<10000
 )
 INSERT INTO demo_sequence SELECT n FROM sequence;`

const storeVolumeSQL = `
 INSERT INTO customers
 SELECT n+3,
   CASE n%24
     WHEN 0 THEN printf('Acme Retail %02d',n)
     WHEN 1 THEN printf('Brightfield Labs %02d',n)
     WHEN 2 THEN printf('Cedar Grove Schools %02d',n)
     WHEN 3 THEN printf('Delta Clinic Group %02d',n)
     WHEN 4 THEN printf('Evergreen Manufacturing %02d',n)
     WHEN 5 THEN printf('Frontier Bank Ops %02d',n)
     WHEN 6 THEN printf('Golden Gate Design %02d',n)
     WHEN 7 THEN printf('Harborview Hotels %02d',n)
     WHEN 8 THEN printf('Ironclad Logistics %02d',n)
     WHEN 9 THEN printf('Juniper Analytics %02d',n)
     WHEN 10 THEN printf('Keystone Legal %02d',n)
     WHEN 11 THEN printf('Lumen Media %02d',n)
     WHEN 12 THEN printf('Maple Leaf Foods HQ %02d',n)
     WHEN 13 THEN printf('North Peak Outdoor %02d',n)
     WHEN 14 THEN printf('Orchid Wellness %02d',n)
     WHEN 15 THEN printf('Pioneer Municipal %02d',n)
     WHEN 16 THEN printf('Quantum Softworks %02d',n)
     WHEN 17 THEN printf('Riverbend University %02d',n)
     WHEN 18 THEN printf('Summit Construction %02d',n)
     WHEN 19 THEN printf('Tidewater Marine %02d',n)
     WHEN 20 THEN printf('Umbrella Insurance %02d',n)
     WHEN 21 THEN printf('Vertex Robotics %02d',n)
     WHEN 22 THEN printf('Willow Creek Farm Co-op %02d',n)
     ELSE printf('Zenith Studio Collective %02d',n)
   END
 FROM demo_sequence WHERE n<=250;
 INSERT INTO products
 SELECT n+3,
   printf('%s %s %02d',
     CASE n%5 WHEN 0 THEN 'Harbor' WHEN 1 THEN 'Metro' WHEN 2 THEN 'Studio' WHEN 3 THEN 'Field' ELSE 'Archive' END,
     CASE n%4 WHEN 0 THEN 'Planner' WHEN 1 THEN 'Marker' WHEN 2 THEN 'Sketchbook' ELSE 'Divider' END, n),
   175+(n*137)%2400
 FROM demo_sequence WHERE n<=32;
 INSERT INTO orders
 SELECT n+4,
   CASE
     WHEN n%11=0 THEN 4
     WHEN n%13=0 THEN 5
     WHEN n%17=0 THEN 6
     WHEN n%19=0 THEN 1
     WHEN n%23=0 THEN 2
     ELSE 1+(n*47+(n/19))%253
   END,
   date('2026-01-01', printf('+%d days',
     CASE
       WHEN n%5=0 THEN 304+(n*3)%61
       WHEN n%7=0 THEN 212+(n*5)%45
       ELSE (n*17+n/43)%300
     END))
 FROM demo_sequence;
 INSERT INTO order_items
 SELECT n+4, 1+(n*13+n/11)%35, 1+(n*7+n/9)%12 FROM demo_sequence;
 INSERT INTO order_items
 SELECT n+4, 1+(n*13+n/11+11)%35, 1+(n*3+n/8)%6 FROM demo_sequence WHERE n%3=0;`

const inventoryVolumeSQL = `
 INSERT INTO stock_items
 SELECT printf('SKU-%03d',n),
   printf('%s %s %03d',
     CASE n%4 WHEN 0 THEN 'Industrial' WHEN 1 THEN 'Retail' WHEN 2 THEN 'Safety' ELSE 'Facility' END,
     CASE n%3 WHEN 0 THEN 'Clamp' WHEN 1 THEN 'Bracket' ELSE 'Panel' END, n),
   CASE n%3 WHEN 0 THEN 'Hardware' WHEN 1 THEN 'Fixtures' ELSE 'Supplies' END
 FROM demo_sequence WHERE n<=150;
 INSERT INTO inventory_movements
 SELECT n+6, printf('SKU-%03d',1+(n*19+n/7)%150),
   CASE (n*7+n/11)%3 WHEN 0 THEN 'N' WHEN 1 THEN 'E' ELSE 'W' END,
   CASE (n+n/11)%5 WHEN 0 THEN 'in' WHEN 1 THEN 'in' ELSE 'out' END,
   1+(n*17+n/13)%96,
   date('2026-01-10',printf('+%d days',
     CASE WHEN n%6=0 THEN 300+(n%50) ELSE (n*23+n/7)%300 END))
 FROM demo_sequence;`

const subscriptionVolumeSQL = `
 INSERT INTO accounts
 SELECT n+3,
   CASE n%10
     WHEN 0 THEN printf('Atlas Cloud %03d',n)
     WHEN 1 THEN printf('Beacon Health %03d',n)
     WHEN 2 THEN printf('Cobalt Robotics %03d',n)
     WHEN 3 THEN printf('Drift Commerce %03d',n)
     WHEN 4 THEN printf('Ember Education %03d',n)
     WHEN 5 THEN printf('Forge Industrial %03d',n)
     WHEN 6 THEN printf('Glacier Finance %03d',n)
     WHEN 7 THEN printf('Helio Media %03d',n)
     WHEN 8 THEN printf('Ion Logistics %03d',n)
     ELSE printf('Jade Analytics %03d',n)
   END,
   CASE n%4 WHEN 0 THEN 'East' WHEN 1 THEN 'West' WHEN 2 THEN 'North' ELSE 'South' END
 FROM demo_sequence WHERE n<=400;
 INSERT INTO subscriptions
 SELECT n+3,n+3,
   CASE n%11 WHEN 0 THEN 'enterprise' WHEN 1 THEN 'team' WHEN 2 THEN 'team' ELSE 'starter' END,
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
   CASE (n*13+n/17)%10
     WHEN 0 THEN 'export' WHEN 1 THEN 'search' WHEN 2 THEN 'search'
     WHEN 3 THEN 'add_to_cart' WHEN 4 THEN 'checkout' WHEN 5 THEN 'purchase'
     ELSE 'view' END,
   CASE WHEN n%37=0 THEN NULL ELSE 70+(n*29+n/13)%1450 END,
   CASE (n+n/7)%3 WHEN 0 THEN 'Windows' WHEN 1 THEN 'Android' ELSE 'iOS' END,
   CASE n%4 WHEN 0 THEN 'Chrome' WHEN 1 THEN 'Safari' WHEN 2 THEN 'Edge' ELSE 'Firefox' END,
   CASE n%6 WHEN 0 THEN 'US' WHEN 1 THEN 'CA' WHEN 2 THEN 'GB' WHEN 3 THEN 'DE' WHEN 4 THEN 'JP' ELSE 'AU' END,
   CASE n%5 WHEN 0 THEN 'CA' WHEN 1 THEN 'ON' WHEN 2 THEN 'ENG' WHEN 3 THEN 'BY' ELSE 'NSW' END,
   printf('sess-%05d',1+(n*7)%2500),
   printf('SKU-%03d',1+(n*11)%150),
   CASE WHEN (n*13+n/17)%10 IN (4,5) THEN 500+(n*41)%15000 END
 FROM demo_sequence;`
