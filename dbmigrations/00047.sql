create table editor_drafts (
  id integer primary key autoincrement,
  blog text not null,
  title text not null default '',
  content blob not null default x'',
  generation integer not null default 0
);
create index index_editor_drafts_blog on editor_drafts (blog, id);

insert into editor_drafts (blog, content)
select substr(key, 13), coalesce(data, x'')
from persistent_cache
where key like 'editorstate!_%' escape '!'
  and length(key) > 12
order by key;

delete from persistent_cache
where key like 'editorstate!_%' escape '!';
