CREATE TABLE customers (id text PRIMARY KEY, name text NOT NULL, address text NOT NULL);
CREATE TABLE orders (id text PRIMARY KEY, customer_id text NOT NULL REFERENCES customers(id), status text NOT NULL, note text);
GRANT SELECT ON customers, orders TO orders_app;
GRANT INSERT, UPDATE ON orders TO orders_app;
