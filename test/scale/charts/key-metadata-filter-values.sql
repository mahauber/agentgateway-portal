SELECT tags::text AS key_metadata
FROM public.usage_monthly GROUP BY tags::text ORDER BY key_metadata ASC
 LIMIT 1000;
