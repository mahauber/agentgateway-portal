SELECT gateway AS gateway
FROM public.usage_monthly GROUP BY gateway ORDER BY gateway ASC
 LIMIT 1000;
