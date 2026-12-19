// Package main is the entry point for GoBlog.
package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"strings"

	"github.com/pquerna/otp/totp"
	"github.com/spf13/cobra"
	"go.goblog.app/app/pkgs/utils"
)

func main() {
	rootCmd := &cobra.Command{
		Use:   "GoBlog",
		Short: "Main application, without any command, the app gets started.",
		Run: func(cmd *cobra.Command, _ []string) {
			app := initializeApp(cmd)
			if err := app.initPlugins(); err != nil {
				app.logErrAndQuit("Failed to init plugins", "err", err)
				return
			}
			app.preStartHooks()
			initializeComponents(app)
			app.startHourlyHooks()
			app.startPprofServer()
			if err := app.startServer(); err != nil {
				app.logErrAndQuit("Failed to start server(s)", "err", err)
			}
			app.shutdown.Wait()
		},
		PersistentPreRun: func(cmd *cobra.Command, _ []string) {
			if cpuprofile, _ := cmd.Flags().GetString("cpuprofile"); cpuprofile != "" {
				r, w := io.Pipe()
				go func() {
					_ = w.CloseWithError(pprof.StartCPUProfile(w))
				}()
				go func() {
					_ = r.CloseWithError(utils.SaveToFile(r, cpuprofile))
				}()
			}
		},
		PersistentPostRun: func(cmd *cobra.Command, _ []string) {
			pprof.StopCPUProfile()
			if memprofile, _ := cmd.Flags().GetString("memprofile"); memprofile != "" {
				runtime.GC()
				r, w := io.Pipe()
				go func() {
					_ = w.CloseWithError(pprof.WriteHeapProfile(w))
				}()
				_ = r.CloseWithError(utils.SaveToFile(r, memprofile))
			}
		},
	}

	// Add flags
	rootCmd.PersistentFlags().String("cpuprofile", "", "write CPU profile to file")
	rootCmd.PersistentFlags().String("memprofile", "", "write memory profile to file")
	rootCmd.PersistentFlags().String("config", "", "use a specific config file")
	rootCmd.Flags().String("demo", "", "run a local in-memory demo using the specified demo directory")
	rootCmd.MarkFlagsMutuallyExclusive("config", "demo")

	// Healthcheck command
	rootCmd.AddCommand(&cobra.Command{
		Use:   "healthcheck",
		Short: "Perform health check",
		Long: `Perform a health check on the GoBlog server.

This command checks if the server is running and healthy. If a healthCheckAddress is configured, it requests the internal /health endpoint, which also verifies that the database is reachable. Otherwise it falls back to checking the public /ping liveness endpoint. It returns exit code 0 if healthy, or 1 if unhealthy.

Useful for container health checks (Docker, Kubernetes) and monitoring systems.

Example:
  ./GoBlog healthcheck
  echo $?  # 0 = healthy, 1 = unhealthy`,
		Run: func(cmd *cobra.Command, _ []string) {
			app := initializeApp(cmd)
			health := app.healthcheckExitCode()
			app.shutdown.ShutdownAndWait()
			os.Exit(health)
		},
	})

	// Link check tool
	checkCmd := &cobra.Command{
		Use:   "check",
		Short: "Check all external links",
		Long: `Check all external links in published posts for broken links.

This command scans all published posts and verifies that external links are still accessible. It reports any broken links (404s, connection errors, etc.) to help you maintain link quality on your blog.

Use --ignore-403 to suppress HTTP 403 responses, which are often false positives caused by bot protection. Use --check-dnsbl to additionally query public DNS blocklists (Spamhaus DBL, SURBL multi) for each linked hostname and report listings - useful for spotting links to domains that have been taken over (e.g. an expired domain repurposed as spam or malware).

Example:
  ./GoBlog check`,
		Run: func(cmd *cobra.Command, _ []string) {
			app := initializeApp(cmd)
			if err := app.initTemplateStrings(); err != nil {
				app.logErrAndQuit("Failed to start check", "err", err)
			}
			ignore403, _ := cmd.Flags().GetBool("ignore-403")
			checkDNSBL, _ := cmd.Flags().GetBool("check-dnsbl")
			opts := &checkOptions{ignore403: ignore403, checkDNSBL: checkDNSBL}
			if err := app.checkAllExternalLinks(opts); err != nil {
				app.logErrAndQuit("Failed to check links", "err", err)
			}
			app.shutdown.ShutdownAndWait()
		},
	}
	checkCmd.Flags().Bool("ignore-403", false, "do not report HTTP 403 responses (often false positives from bot protection)")
	checkCmd.Flags().Bool("check-dnsbl", false, "also check linked domains against public DNS blocklists (Spamhaus DBL, SURBL multi)")
	rootCmd.AddCommand(checkCmd)

	// Markdown export command
	rootCmd.AddCommand(&cobra.Command{
		Use:   "export [directory]",
		Short: "Export markdown files",
		Long: `Export all posts as Markdown files with front matter.

This command exports all posts from the database to individual Markdown files, preserving the front matter metadata (title, date, tags, etc.). This is useful for backups, migration to other platforms, or version control.

If no directory is specified, files are exported to the current directory.

Example:
  ./GoBlog export ./backup
  ./GoBlog export  # exports to current directory`,
		Args: cobra.MaximumNArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			app := initializeApp(cmd)
			var dir string
			if len(args) > 0 {
				dir = args[0]
			}
			if err := app.exportMarkdownFiles(dir); err != nil {
				app.logErrAndQuit("Failed to export markdown files", "err", err)
			}
			app.shutdown.ShutdownAndWait()
		},
	})

	activityPubCmd := &cobra.Command{
		Use:   "activitypub",
		Short: "ActivityPub related tasks",
		Long: `ActivityPub related tasks for managing your Fediverse presence.

These commands help you manage your ActivityPub/Fediverse account, including follower management and account migration.`,
	}

	activityPubCmd.AddCommand(&cobra.Command{
		Use:   "refetch-followers <blog>",
		Short: "Refetch ActivityPub followers",
		Long: `Refetch and update ActivityPub follower information from remote servers.

This command contacts each follower's home server to refresh their profile information (username, inbox URL, etc.). This is useful if follower data has become stale or if there were federation issues.

Example:
  ./GoBlog activitypub refetch-followers default`,
		Args: cobra.ExactArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			app := initializeApp(cmd)
			if !app.apEnabled() {
				app.logErrAndQuit("ActivityPub not enabled")
				return
			}
			if err := app.initActivityPubBase(); err != nil {
				app.logErrAndQuit("Failed to init ActivityPub base", "err", err)
				return
			}
			blog := args[0]
			if err := app.apRefetchFollowers(blog); err != nil {
				app.logErrAndQuit("Failed to refetch ActivityPub followers", "blog", blog, "err", err)
			}
			app.shutdown.ShutdownAndWait()
		},
	})

	activityPubCmd.AddCommand(&cobra.Command{
		Use:   "check-followers <blog>",
		Short: "Check all ActivityPub followers and optionally clean up stale ones",
		Long: `Check all ActivityPub followers to see if they still exist or have moved.

This command contacts each follower's home server and reports:
- Followers that are still active (ok)
- Followers whose accounts no longer exist (gone)
- Followers who have moved to a new account (moved)

After the check, you will be prompted to confirm removal of gone and moved followers from the database.

Example:
  ./GoBlog activitypub check-followers default`,
		Args: cobra.ExactArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			app := initializeApp(cmd)
			if !app.apEnabled() {
				app.logErrAndQuit("ActivityPub not enabled")
				return
			}
			if err := app.initActivityPubBase(); err != nil {
				app.logErrAndQuit("Failed to init ActivityPub base", "err", err)
				return
			}
			blog := args[0]
			results, err := app.apCheckFollowers(blog)
			if err != nil {
				app.logErrAndQuit("Failed to check ActivityPub followers", "blog", blog, "err", err)
				return
			}
			if len(results) == 0 {
				fmt.Println("No followers found.")
				app.shutdown.ShutdownAndWait()
				return
			}
			var okCount, goneCount, movedCount, errorCount int
			for _, r := range results {
				switch r.status {
				case "ok":
					okCount++
				case "gone":
					goneCount++
					fmt.Printf("GONE:  %s (%s)\n", r.follower.follower, r.follower.username)
					if r.err != nil {
						fmt.Printf("       Error: %v\n", r.err)
					}
				case "moved":
					movedCount++
					fmt.Printf("MOVED: %s (%s) -> %s\n", r.follower.follower, r.follower.username, r.movedTo)
				case "error":
					errorCount++
					fmt.Printf("ERROR: %s (%s): %v\n", r.follower.follower, r.follower.username, r.err)
				}
			}
			fmt.Printf("\nSummary: %d ok, %d gone, %d moved, %d errors (total: %d)\n", okCount, goneCount, movedCount, errorCount, len(results))
			toRemove := goneCount + movedCount
			if toRemove == 0 {
				fmt.Println("Nothing to clean up.")
				app.shutdown.ShutdownAndWait()
				return
			}
			fmt.Printf("\n%d followers can be removed (gone + moved).\n", toRemove)
			var removed int
			for _, r := range results {
				if r.status != "gone" && r.status != "moved" {
					continue
				}
				label := "GONE"
				detail := ""
				if r.status == "moved" {
					label = "MOVED"
					detail = " -> " + r.movedTo
				}
				fmt.Printf("Remove %s %s (%s)%s? (y/N): ", label, r.follower.follower, r.follower.username, detail)
				var confirm string
				_, _ = fmt.Scanln(&confirm)
				if confirm != "y" && confirm != "Y" {
					continue
				}
				if err := app.db.apRemoveFollower(blog, r.follower.follower); err != nil {
					fmt.Printf("  Error removing: %v\n", err)
					continue
				}
				removed++
			}
			fmt.Printf("Removed %d followers.\n", removed)
			app.shutdown.ShutdownAndWait()
		},
	})

	activityPubCmd.AddCommand(&cobra.Command{
		Use:   "add-follower <blog> <actor>",
		Short: "Manually add an ActivityPub follower",
		Long: `Manually add an ActivityPub follower by actor IRI or @user@instance handle.

This command resolves the given account (via WebFinger if a handle is provided), fetches the remote actor profile, and adds it to the follower database. This is useful for re-adding followers that were accidentally removed.

Examples:
  ./GoBlog activitypub add-follower default https://mastodon.example.com/users/alice
  ./GoBlog activitypub add-follower default @alice@mastodon.example.com`,
		Args: cobra.ExactArgs(2),
		Run: func(cmd *cobra.Command, args []string) {
			app := initializeApp(cmd)
			if !app.apEnabled() {
				app.logErrAndQuit("ActivityPub not enabled")
				return
			}
			if err := app.initActivityPubBase(); err != nil {
				app.logErrAndQuit("Failed to init ActivityPub base", "err", err)
				return
			}
			blog := args[0]
			actor := args[1]
			if err := app.apAddFollowerManually(blog, actor); err != nil {
				app.logErrAndQuit("Failed to add follower", "blog", blog, "actor", actor, "err", err)
				return
			}
			fmt.Printf("Successfully added follower %s to blog %s\n", actor, blog)
			app.shutdown.ShutdownAndWait()
		},
	})

	activityPubCmd.AddCommand(&cobra.Command{
		Use:   "move-followers <blog> <target>",
		Short: "Move all followers to a new Fediverse account by sending Move activities",
		Long: `Move all followers from the GoBlog ActivityPub account to a new Fediverse account.

This command sends a Move activity to all followers, instructing them to follow the new account instead. Before running this command:

1. Set up the new account on the target Fediverse server
2. Add the GoBlog account URL to the new account's "alsoKnownAs" aliases
3. Run this command to initiate the move

Example:
  ./GoBlog activitypub move-followers default https://mastodon.example.com/users/newaccount`,
		Args: cobra.ExactArgs(2),
		Run: apSendQueueCommand(func(app *goBlog, args []string) {
			blog := args[0]
			target := args[1]
			if err := app.apMoveFollowers(blog, target); err != nil {
				app.logErrAndQuit("Failed to move ActivityPub followers", "blog", blog, "target", target, "err", err)
			}
		}),
	})

	activityPubCmd.AddCommand(&cobra.Command{
		Use:   "clear-moved <blog>",
		Short: "Clear the movedTo setting for a blog after an account migration",
		Long: `Clear the movedTo setting for a blog's ActivityPub account.

After using move-followers to migrate followers to a new account, the blog's ActivityPub profile will show "movedTo" pointing to the new account. Use this command to clear that setting if you want to undo the migration or if you accidentally set the wrong target.

Note: Clearing movedTo does not undo the Move activity that was already sent. Followers who have already moved to follow the new account will not be automatically moved back.

Example:
  ./GoBlog activitypub clear-moved default`,
		Args: cobra.ExactArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			app := initializeApp(cmd)
			if !app.apEnabled() {
				app.logErrAndQuit("ActivityPub not enabled")
				return
			}
			blog := args[0]
			if _, ok := app.cfg.Blogs[blog]; !ok {
				app.logErrAndQuit("Blog not found", "blog", blog)
				return
			}
			if err := app.deleteApMovedTo(blog); err != nil {
				app.logErrAndQuit("Failed to clear movedTo setting", "blog", blog, "err", err)
			}
			fmt.Printf("Cleared movedTo setting for blog %s\n", blog)
			app.shutdown.ShutdownAndWait()
		},
	})

	activityPubCmd.AddCommand(&cobra.Command{
		Use:   "domainmove <old-domain> <new-domain>",
		Short: "Send Move activities for a domain change",
		Long: `Send Move activities to all followers for a domain change.

This command is used when you're changing your GoBlog domain (e.g., from old.example.com to new.example.com). It sends Move activities from the old domain's actor to notify followers that the account has moved to the new domain.

Before running this command:

1. Configure both domains in your server config (add old domain to altAddresses)
2. Ensure both domains point to this GoBlog instance
3. Restart GoBlog to apply the configuration
4. Run this command to send Move activities

The old domain's actor will have movedTo pointing to the new domain, and the new domain's actor will have alsoKnownAs including the old domain.

Example:
  ./GoBlog activitypub domainmove http://old.example.com http://new.example.com`,
		Args: cobra.ExactArgs(2),
		Run: apSendQueueCommand(func(app *goBlog, args []string) {
			oldDomain := args[0]
			newDomain := args[1]
			if err := app.apDomainMove(oldDomain, newDomain); err != nil {
				app.logErrAndQuit("Failed to send domain move activities", "oldDomain", oldDomain, "newDomain", newDomain, "err", err)
			}
		}),
	})
	rootCmd.AddCommand(activityPubCmd)

	setupCmd := &cobra.Command{
		Use:   "setup",
		Short: "Set up user credentials (username, password, and optionally TOTP)",
		Long: `Set up user credentials for GoBlog authentication.

This command allows you to configure the login credentials for your GoBlog instance, including username, password, and optional TOTP two-factor authentication. The password is securely hashed using bcrypt before storage.

This is useful for initial setup or when you need to reset credentials without accessing the web interface.

Examples:
  ./GoBlog setup --username admin --password "secure-password"
  ./GoBlog setup --username admin --password "secure-password" --totp`,
		Run: func(cmd *cobra.Command, _ []string) {
			app := initializeApp(cmd)

			username, _ := cmd.Flags().GetString("username")
			password, _ := cmd.Flags().GetString("password")
			setupTOTP, _ := cmd.Flags().GetBool("totp")

			if username == "" || password == "" {
				fmt.Println("Error: --username and --password are required")
				app.shutdown.ShutdownAndWait()
				os.Exit(1)
			}

			// Update username
			if err := app.saveSettingValue(userNickSetting, username); err != nil {
				app.logErrAndQuit("Failed to save username", "err", err)
				return
			}
			app.cfg.User.Nick = username
			fmt.Println("Username set to:", username)

			// Set password
			if err := app.setPassword(password); err != nil {
				app.logErrAndQuit("Failed to set password", "err", err)
				return
			}
			fmt.Println("Password has been set (stored as secure hash)")

			// Setup TOTP if requested
			if setupTOTP {
				key, err := totp.Generate(totp.GenerateOpts{
					Issuer:      app.cfg.Server.PublicAddress,
					AccountName: username,
				})
				if err != nil {
					app.logErrAndQuit("Failed to generate TOTP secret", "err", err)
					return
				}
				if err := app.setTOTPSecret(key.Secret()); err != nil {
					app.logErrAndQuit("Failed to save TOTP secret", "err", err)
					return
				}
				fmt.Println("TOTP has been enabled")
				fmt.Println("TOTP Secret:", key.Secret())
				fmt.Println("Use this secret with your authenticator app (e.g., Google Authenticator, Authy)")
			}

			fmt.Println("\nSetup complete!")
			app.shutdown.ShutdownAndWait()
		},
	}
	setupCmd.Flags().String("username", "", "Login username (required)")
	setupCmd.Flags().String("password", "", "Login password (required)")
	setupCmd.Flags().Bool("totp", false, "Enable TOTP two-factor authentication")
	rootCmd.AddCommand(setupCmd)

	mediaCmd := &cobra.Command{
		Use:   "media",
		Short: "Media management commands",
		Long: `Media management commands for migrating and maintaining media files.

These commands help you manage your media library, including migrating old compressed images to the new optimization system.`,
	}

	migrateCmd := &cobra.Command{
		Use:   "migrate",
		Short: "Migrate old compressed images to optimized storage",
		Long: `Discover, verify, and migrate old compressed images to the new imgproxy-based optimization system.

Uses perceptual hashing (dHash) to discover original/compressed pairs, optimizes originals with the new system, replaces URLs in post content and parameters, and deletes unused compressed files.

Examples:
  ./GoBlog media migrate --discover-only
  ./GoBlog media migrate --threshold 4 --limit 10
  ./GoBlog media migrate --yes
  ./GoBlog media migrate --preview --limit 5`,
		Run: func(cmd *cobra.Command, _ []string) {
			app := initializeApp(cmd)
			app.initMediaOptimization()
			yes, _ := cmd.Flags().GetBool("yes")
			dryRun, _ := cmd.Flags().GetBool("dry-run")
			threshold, _ := cmd.Flags().GetInt("threshold")
			discoverOnly, _ := cmd.Flags().GetBool("discover-only")
			limit, _ := cmd.Flags().GetInt("limit")
			preview, _ := cmd.Flags().GetBool("preview")

			app.mediaMigrate(&migrationConfig{
				yes:          yes,
				dryRun:       dryRun,
				threshold:    threshold,
				discoverOnly: discoverOnly,
				limit:        limit,
				preview:      preview,
			})
			app.shutdown.ShutdownAndWait()
		},
	}
	migrateCmd.Flags().Bool("yes", false, "skip confirmation, process all pairs")
	migrateCmd.Flags().Bool("dry-run", false, "show what would be done, make no changes")
	migrateCmd.Flags().Int("threshold", 10, "max Hamming distance for grouping")
	migrateCmd.Flags().Bool("discover-only", false, "only show discovered pairs, make no changes")
	migrateCmd.Flags().Int("limit", 0, "process at most N groups")
	migrateCmd.Flags().Bool("preview", false, "show image previews using timg (requires timg in PATH)")
	mediaCmd.AddCommand(migrateCmd)

	optimizeCmd := &cobra.Command{
		Use:   "optimize [file]",
		Short: "Optimize a media file using imgproxy",
		Long: `Optimize a media file using imgproxy, generating optimized variants.

The file should be specified by its hash-based filename (e.g. abc123.jpg).
This works the same as the "Optimize" button in the media files editor subpage.

Example:
  ./GoBlog media optimize abc123.jpg`,
		Args: cobra.ExactArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			app := initializeApp(cmd)
			app.initMediaOptimization()

			filename := args[0]
			ext := filepath.Ext(filename)
			hash := strings.TrimSuffix(filename, ext)

			app.info("Optimizing", "file", filename)
			app.optimizeMediaFile(hash, ext)
			app.info("Done optimizing media file")
			app.shutdown.ShutdownAndWait()
		},
	}
	mediaCmd.AddCommand(optimizeCmd)

	checkFormatsCmd := &cobra.Command{
		Use:   "checkFormats",
		Short: "Check for missing image format and size variants",
		Long: `Check if any images are missing optimized variants.

Scans all media files and compares the existing optimized variants against the
configured formats and widths. Reports each missing format_width combination
(e.g. avif_800, jpeg_2000) per original image.

Examples:
  ./GoBlog media checkFormats
  ./GoBlog media checkFormats --has-variants`,
		Run: func(cmd *cobra.Command, _ []string) {
			app := initializeApp(cmd)
			app.initMediaOptimization()

			hasVariants, _ := cmd.Flags().GetBool("has-variants")

			results, err := app.checkMediaFormats(hasVariants)
			if err != nil {
				app.logErrAndQuit("Failed to check media formats", "err", err)
				return
			}

			if len(results) == 0 {
				if hasVariants {
					app.info("All previously optimized images have all configured formats")
				} else {
					app.info("All images have all configured formats")
				}
			} else {
				app.info("Images with missing variants:", "count", len(results))
				for _, r := range results {
					app.info("Missing variants", "file", r.Hash+r.Extension, "missing", strings.Join(r.MissingVariants, ", "))
				}
			}

			app.shutdown.ShutdownAndWait()
		},
	}
	checkFormatsCmd.Flags().Bool("has-variants", false, "only show images that have at least one variant")
	mediaCmd.AddCommand(checkFormatsCmd)

	rootCmd.AddCommand(mediaCmd)

	// Execute the root command
	if err := rootCmd.Execute(); err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
}

func initializeApp(cmd *cobra.Command) *goBlog {
	app := &goBlog{
		httpClient:     newHTTPClient(),
		ssrfHTTPClient: newSSRFProtectedHTTPClient(),
	}
	configfile, _ := cmd.Flags().GetString("config")
	demoDir, _ := cmd.Flags().GetString("demo")
	if demoDir != "" {
		configfile = filepath.Join(demoDir, "config.yml")
	}
	if err := app.loadConfigFile(configfile); err != nil {
		app.logErrAndQuit("Failed to load config file", "err", err)
		return nil
	}
	if !cmd.HasParent() {
		if err := app.validateConfig(); err != nil {
			app.logErrAndQuit("Failed to init config", "err", err)
			return nil
		}
		// Reclaim excess logs before SQLite needs space for its WAL or migrations.
		if err := app.initHTTPLog(); err != nil {
			app.logErrAndQuit("Failed to initialize access log", "err", err)
			return nil
		}
	}
	if demoDir != "" {
		if err := app.seedDemo(demoDir); err != nil {
			app.logErrAndQuit("Failed to prepare demo", "err", err)
			return nil
		}
	}
	if err := app.initConfig(false); err != nil {
		app.logErrAndQuit("Failed to init config", "err", err)
		return nil
	}
	return app
}

func initializeComponents(app *goBlog) {
	app.info("Initialize components...")

	for _, f := range []func() error{
		app.initTemplateAssets, app.initTemplateStrings, app.initRegexRedirects,
		app.initNotificationURLs, app.initActivityPub, app.initWebAuthn, app.initOIDC,
	} {
		if err := f(); err != nil {
			app.logErrAndQuit("Failed to initialize", "err", err)
			return
		}
	}
	for _, f := range []func(){
		app.initProfileImageSecret, app.initMediaOptimization, app.initWebmention, app.initTelegram, app.initAtproto,
		app.initTTS, app.initSessions, app.startPostsScheduler, app.initPostsDeleter,
		app.initIndexNow,
	} {
		f()
	}

	app.info("Initialized components")
}

func apSendQueueCommand(fn func(app *goBlog, args []string)) func(cmd *cobra.Command, args []string) {
	return func(cmd *cobra.Command, args []string) {
		app := initializeApp(cmd)
		if !app.apEnabled() {
			app.logErrAndQuit("ActivityPub not enabled")
			return
		}
		if err := app.initActivityPubBase(); err != nil {
			app.logErrAndQuit("Failed to init ActivityPub base", "err", err)
			return
		}
		app.initAPSendQueue()
		fn(app, args)
		app.shutdown.ShutdownAndWait()
	}
}

func (a *goBlog) logErrAndQuit(msg string, args ...any) {
	a.error(msg, args...)
	a.shutdown.ShutdownAndWait()
	a.closeHTTPLog()
	os.Exit(1)
}
