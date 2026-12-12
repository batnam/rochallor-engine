-- JSONB normalizes object keys. Arrays keep the author's first-match order.
-- Existing versions retain their original effective JSONB order.
ALTER TABLE workflow_definition ADD COLUMN branch_order JSONB NOT NULL DEFAULT '{}';
