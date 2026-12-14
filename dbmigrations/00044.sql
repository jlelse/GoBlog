create table menuitems (
    blog text not null,
    menu text not null check (menu in ('main', 'footer')),
    position integer not null check (position >= 0),
    title text not null,
    link text not null,
    primary key (blog, menu, position)
) without rowid;
