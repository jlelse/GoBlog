# Settings UI

Access `/settings` (requires login) to configure blog and user preferences without editing YAML. Settings are stored in the database and persist across restarts.

## Blog Settings

### Title and Description

Set the blog title and subtitle (description) that appear in the header, feeds, and metadata.

### Long Description

An additional, more extensive blog description. When set, it is used as the `<meta name="description">` on blog index and other pages without a more specific description, and it appears in the generated `llms.txt`.

### Announcement Banner

In **Settings → Blog**, enter a message under **Announcement banner** and select **Update**. The banner appears above the header on every page of that blog. Clear the field and select **Update** to hide it. Markdown formatting and links are supported, for example `**New:** [Read the latest updates](/updates)`. Images, their alt text, and raw HTML are ignored.

On the first start after upgrading, GoBlog imports each blog's `announcement.text` from YAML. You can then remove the `announcement` block. Later starts use only the database, even after you clear the banner.

### llms.txt

GoBlog automatically serves an [`llms.txt`](https://llmstxt.org) file at `/llms.txt` describing each configured blog. It uses the blog title, language, and (long) description and includes links to the blog, its sitemap, enabled features (photos, search, statistics, blogroll, geo map, contact, ...), sections, taxonomies with their values, and the configured menus. Blogs without a subpath are listed first, followed by subpath blogs.

### Menus

Open **Settings → Menus** for the blog you want to edit. The main menu appears in the header and the footer menu at the bottom of the page. Enter a title and a site-relative link (e.g., `/posts`) or an absolute URL under **New menu item**, then select **Update**. Edit existing links directly, use the arrows to reorder them, or select **Delete** to remove a link. Each action saves the whole menu. Removing the last link hides the menu.

On the first start after upgrading, GoBlog imports each blog's `menus.main` and `menus.footer` from YAML, preserving link order. You can then remove `menus` from the configuration file. Later starts use only the database, even if the blog started with no menus or you deleted all links.

### Sections

Manage post sections (e.g., "posts", "notes", "photos"). Each section can have:

- **Title and description**: Displayed on the section index page
- **Path template**: Custom URL pattern for posts in this section. Uses Go template syntax with variables: `.Section`, `.Slug`, `.Year`, `.Month`, `.Day`, `.BlogPath`. Example: `{{printf "/%v/%v/%v/%v" .Section .Year .Month .Slug}}`
- **Show full content**: Display full post content instead of summaries on index pages
- **Hide on main index**: Exclude this section's posts from the blog homepage (still accessible at the section URL)

Set the default section for new posts using the dropdown.

### Reactions

Enable emoji reactions on posts. Configure which emoji are available (comma-separated list of actual emoji characters). Default reactions: ❤️, 👍, 🎉, 😂, 😱.

## User Settings

### Profile

- **Full name**: Displayed on posts and in feeds
- **Username**: Used for login
- **Email address**: Used in feeds (RSS/Atom/JSON)
- **Profile image**: Upload or delete. Automatically used for favicons, Fediverse actor image, and feed icons.

### Password

Set, change, or delete your password. Passwords are hashed with bcrypt before storage. To delete a password, you must have at least one passkey registered.

### TOTP (Two-Factor Authentication)

Enable TOTP for additional security. When enabled:

1. A secret is displayed for manual entry into your authenticator app
2. Enter the 6-digit code to confirm setup
3. Disable TOTP at any time (with confirmation)

### Passkeys (WebAuthn)

Register passkeys for passwordless login. You can:

- Register multiple passkeys (e.g., for different devices)
- Rename passkeys for easy identification
- Delete passkeys you no longer need

### App Passwords

Create API tokens for third-party applications (Micropub clients, MCP servers, etc.). Each token is shown once on creation and never again. Use with Basic Authentication (any username works):

```bash
curl -u "anyuser:YOUR_APP_PASSWORD" https://yourblog.com/micropub
```

### Connected Apps

Open **Settings → Security → Connected apps** (`/settings/connected-apps`) to see which websites and apps have an IndieAuth access token for your account. Each client appears once, most recently authorized first. **Scopes** lists the permissions granted across that app’s current tokens. **No explicit scopes** means none of those tokens names a scope.

Choose **Revoke access** next to an app to invalidate all its current tokens and remove it from the list. Other apps keep their access.

## General Settings

These are per-blog boolean toggles:

| Setting | Description |
|---------|-------------|
| Hide old content warning | Suppress the "1 year+" age warning banner on old posts |
| Hide share button | Remove the share button from post pages |
| Hide translate button | Remove the translate button from post pages |
| Hide read aloud button | Remove the read-aloud button from post pages |
| Auto-fetch reply title | Automatically fetch and insert the title of the page being replied to |
| Auto-fetch reply context | Automatically fetch and insert context content from the replied-to page |
| Auto-fetch like title | Automatically fetch and insert the title of the page being liked |
| Auto-fetch like context | Automatically fetch and insert context content from the liked page |

## Webmention Settings

These are global settings (not per-blog):

| Setting | Description |
|---------|-------------|
| Disable sending | Stop sending webmentions for all posts |
| Disable receiving | Disable the receiving webmention endpoint and comments for all blogs |
| Disable inter-GoBlog mentions | Prevent posts from sending webmentions to other posts on the same GoBlog instance |

### Block List

Block specific hosts from sending or receiving webmentions. Each entry has:
- **Host**: The domain to block
- **Incoming**: Block webmentions from this host
- **Outgoing**: Block webmentions to this host
