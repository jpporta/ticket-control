-- name: GetPrinterConfig :one
SELECT value from config where key = 'thermal-printer' LIMIT 1;

-- name: GetQuietHoursConfig :one
SELECT value from config where key = 'quiet-hours' LIMIT 1;
