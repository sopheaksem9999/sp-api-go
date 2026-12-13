select line from (
  select 'column|' || c.table_name || '|' || lpad(c.ordinal_position::text, 3, '0') || '|' || c.column_name || '|' || c.data_type || '|' ||
         coalesce(c.character_maximum_length::text, '') || '|' || c.is_nullable || '|' ||
         coalesce(regexp_replace(c.column_default, 'nextval\(.*', 'nextval'), '') as line
    from information_schema.columns c
   where c.table_schema = 'public' and c.table_name like 'sp\_%'
  union all
  select 'index|' || tablename || '|' || indexname || '|' || indexdef
    from pg_indexes where schemaname = 'public' and tablename like 'sp\_%'
  union all
  select 'constraint|' || conrelid::regclass::text || '|' || conname || '|' || pg_get_constraintdef(oid)
    from pg_constraint where connamespace = 'public'::regnamespace and conrelid::regclass::text like 'sp\_%'
  union all
  select 'sequence|' || relname from pg_class where relkind = 'S' and relnamespace = 'public'::regnamespace and relname like 'sp\_%'
  union all
  select 'table|' || table_name from information_schema.tables where table_schema = 'public' and table_name like 'sp\_%'
) s order by line
