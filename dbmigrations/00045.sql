alter table webmentions add column target_key text;
update webmentions set target_key = lowerunescaped(target);
drop index index_wm_target;
create index index_wm_target_key on webmentions (target_key, created);
