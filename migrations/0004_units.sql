-- The foreign keys on dependent tables follow the catalog's rename.
BEGIN;
ALTER TABLE IF EXISTS document RENAME TO unit;
UPDATE unit
  SET kind = 'workbook'
  WHERE schema_id = 'grove.workbook' AND kind = 'spreadsheet';
COMMIT;
