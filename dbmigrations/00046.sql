drop index index_posts_priority;
create index index_posts_listing on posts(status, blog, visibility, priority desc, published desc, section);
