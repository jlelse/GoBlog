INSERT INTO settings (name, value) VALUES
    ('default---blogtitle', 'Towpath Notes'),
    ('default---blogdescription', 'Walks, gardens and kitchen experiments around Oxford.'),
    ('default---blogannouncement', '**New walks:** [Explore the map](/map) or [see how it works](/posts/field-guide).'),
    ('default---reactionsenabled', '1'),
    ('default---reactions', '❤️,👍,🎉,🌱,🥾')
ON CONFLICT(name) DO UPDATE SET value = excluded.value;

CREATE TEMP TABLE samples (slug, published, title, tag, content);
INSERT INTO samples VALUES
    ('field-guide', '2025-06-15', 'How the walking map works', 'notebook',
     'Open the [map](/map) to see where each walk starts. Select a line to read the trip report.

The map uses two JSON feeds: [recorded tracks](/map/tracks.json) and [named places](/map/locations.json).
You can also see [reader reactions to the river walk](/-/reactions?path=/posts/river).'),
    ('meadow', '2025-06-12', 'Across Port Meadow', 'walks',
     'We set out before breakfast. By the time we reached the bend, the mist had lifted and a pair of swifts were skimming the grass.'),
    ('river', '2025-06-08', 'Along the river', 'walks',
     'We followed the towpath to the old mill. [Read Sam’s comment](/comment/1).'),
    ('garden', '2025-05-12', 'Garden notes', 'garden',
     'The **first peas** are up. The beans will need another week.'),
    ('bridge', '2025-04-04', 'The footbridge', 'walks',
     'The bridge is open again. [More river notes](/search/cml2ZXI=).'),
    ('seedlings', '2025-03-16', 'A windowsill experiment', 'garden',
     '| Tray | Seeds | Sprouted |
| --- | ---: | ---: |
| Sunny | 12 | 11 |
| Shaded | 12 | 7 |'),
    ('museum', '2025-02-02', 'A rainy afternoon at the museum', 'notebook',
     'I went in to see the fossils and spent an hour looking at the ironwork in the roof.'),
    ('frost', '2025-01-05', 'First frost', 'garden',
     'The broad beans survived the night under fleece. The last nasturtiums did not.'),
    ('market', '2024-12-14', 'Market day', 'kitchen',
     'A basket of parsnips, two leeks and a bunch of thyme. Tomorrow: [soup](/posts/soup).'),
    ('leaves', '2024-11-02', 'Leaves for next spring', 'garden',
     'I filled two wire bins with wet leaves. Next autumn we’ll sift the leaf mould for potting mix.'),
    ('locks', '2024-09-21', 'Waiting at the lock', 'walks',
     'Three boats queued for the lock. We finished our sandwiches before the last one came through.'),
    ('sauce', '2024-08-04', 'Roasted tomato sauce', 'kitchen',
     '1. Halve the [tomatoes](/posts/harvest).
2. Roast with garlic until the edges darken.
3. Blend with basil and a spoonful of olive oil.'),
    ('rain', '2024-04-20', 'Reading the rain gauge', 'notebook',
     'A tiny shell command for adding up my daily rainfall readings:

```sh
paste -sd+ rainfall.txt | bc
```'),
    ('canal', '2023-12-10', 'Canal reflections', 'walks',
     'The water was so still that the painted names of the narrowboats were legible upside down.'),
    ('swifts', '2023-08-06', 'Last swifts of summer', 'wildlife',
     'All week the swifts flew low over the allotments. This morning the sky was quiet. I marked the date to compare with next summer.'),
    ('picnic', '2023-07-08', 'Picnic in the parks', 'kitchen',
     'We packed a loaf of [bread](/posts/bread), sharp cheddar and the first cucumbers of the season.'),
    ('bread', strftime('2024-%m-%d', 'now', 'localtime'), 'Daily bread', 'kitchen',
     'For a small loaf:

- 300 g flour
- 200 g water
- 6 g salt
- 3 g yeast'),
    ('harvest', '2024-08-03', 'Tomato harvest', 'garden',
     'We picked enough tomatoes for three jars of sauce.'),
    ('orchard', '2023-10-11', 'Orchard walk', 'walks',
     'The last apples were still hanging over the lane.'),
    ('soup', '2023-03-19', 'Spring soup', 'kitchen',
     'A handful of fresh herbs makes all the difference.');

INSERT INTO posts (path, content, published, updated, blog, section, status, visibility, wordcount, charcount)
SELECT '/posts/' || slug, content, published || 'T12:00:00Z', '', 'default', 'posts', 'published', 'public',
       wordcount(mdtext(content)), charcount(mdtext(content))
FROM samples;
INSERT INTO post_parameters (path, parameter, value)
SELECT '/posts/' || slug, 'title', title FROM samples
UNION ALL
SELECT '/posts/' || slug, 'tags', tag FROM samples;
INSERT INTO post_parameters (path, parameter, value) VALUES
    ('/posts/river', 'tags', 'wildlife'),
    ('/posts/meadow', 'tags', 'wildlife'),
    ('/posts/harvest', 'tags', 'kitchen'),
    ('/posts/river', 'location', 'geo:51.74864,-1.25743;name=Folly Bridge'),
    ('/posts/river', 'location', 'geo:51.74483,-1.26352;name=Grandpont'),
    ('/posts/meadow', 'location', 'geo:51.76694,-1.28275;name=Port Meadow'),
    ('/posts/bridge', 'location', 'geo:51.75915,-1.27691;name=Isis Bridge'),
    ('/posts/museum', 'location', 'geo:51.75875,-1.25543;name=Natural History Museum'),
    ('/posts/market', 'location', 'geo:51.75288,-1.25717;name=Covered Market'),
    ('/posts/locks', 'location', 'geo:51.77485,-1.29420;name=Godstow Lock'),
    ('/posts/picnic', 'location', 'geo:51.76207,-1.25232;name=University Parks'),
    ('/posts/river', 'gpx', ?),
    ('/posts/meadow', 'gpx', ?);
INSERT INTO posts_fts(posts_fts) VALUES ('rebuild');

INSERT INTO reactions (path, reaction, count) VALUES
    ('/posts/river', '❤️', 12), ('/posts/river', '🥾', 5),
    ('/posts/garden', '🌱', 8), ('/posts/meadow', '👍', 4),
    ('/posts/bridge', '🎉', 3), ('/posts/bread', '❤️', 7);
INSERT INTO comments (target, name, website, comment)
VALUES ('/posts/river', 'Sam', '', 'I saw a heron by the mill!'),
       ('/posts/garden', 'Kit', '', 'My peas have just started climbing.'),
       ('/posts/meadow', 'Alex', '', 'The meadow is lovely at sunset too.');
INSERT INTO menuitems (blog, menu, position, title, link) VALUES
    ('default', 'main', 0, 'Home', '/'),
    ('default', 'main', 1, 'Tags', '/tags'),
    ('default', 'main', 2, 'Search', '/search'),
    ('default', 'main', 3, 'Statistics', '/statistics'),
    ('default', 'main', 4, 'Random', '/random'),
    ('default', 'main', 5, 'On this day', '/onthisday'),
    ('default', 'main', 6, 'Map', '/map');
DROP TABLE samples;
