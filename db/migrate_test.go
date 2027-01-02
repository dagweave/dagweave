package db

import (
	"bytes"
	"log"
	"os"
	"strings"
	"testing"
)

// The sha256 of every migration that has shipped. A file that has run against a
// real database is frozen, and the tidy-up pass that reformats an old one will
// not otherwise announce itself. Adding a migration adds a line here in the same
// commit; editing one that is already listed is what this catches.
var shipped = map[string]string{
	"0001_baseline.sql":                                                "a47e97ed04d3aeb0d17877a5e6339f9c7c8eb65b2d56487134713976bad3ac4e",
	"0002_drop_users_stripe_customer_id.sql":                           "61fbbf82372c7a1d0e64928ba86d1a8c14459edded0c63975201f071c18fbe4e",
	"0003_runs_live_cluster_index.sql":                                 "8680e1a08a8360bc39ed1a46ed0f4516fa76c92cd010664ac2f6001e7485e843",
	"0004_api_token_usage.sql":                                         "248cdec87ac3603ceabfb29e4e7391e110698543b13d1882916dc467fc3f4d27",
	"0005_users_mfa_failed_attempts.sql":                               "035c3ebc000ae8d322f070fe76e002409394676e7a6a3f7a6fe3fa105d52dc78",
	"0006_github_installations.sql":                                    "2ee86d3c091741e001b51c8e676cab4ed11d0e064099940a4dbb71a6626cb8d7",
	"0007_api_rate_counters.sql":                                       "84e648728dc218d2de02ae61903b55f1c57d85579c66eefb1e2f386805e40501",
	"0008_log_usage_counter_read_at.sql":                               "1acb7fe732f7177f46e966fe07186053ca575d1b8cc61390b5e03cd9a5234140",
	"0009_webhook_nonces.sql":                                          "a862de8945c34b338dbe462d6d6ff9428defdc8adef62f3bccb5caf29aa66a87",
	"0011_connector_stream_lease.sql":                                  "1fc0162f9c4b1ca3884e920efd7835b4e9c209b9836b34096a19d5c4f109d34a",
	"0015_runs_cluster_created_index.sql":                              "f96705a3fad85e4db7e489777c3c462ae4c2aa05592a2a7361b8b167ea7bbdd3",
	"0018_runs_input_artifacts.sql":                                    "5f7bd58d3230ed696681442bf8d58133e28963ef047df902f9364b15c18b2cce",
	"0021_clear_signed_trigger_secret_hash.sql":                        "ef23b4e026ea6a32ffeeeb028cd45612d7388bf6911910a7c363b17b0340694b",
	"0023_forget_unconfirmed_template_installs.sql":                    "58f2206c1ff8392a8b40098a4b6b62e80f9a53a6a14c4865396d760ee9b5ee03",
	"0026_connector_oversized_report.sql":                              "655b15015ccbb38afa66989acf5c7757307a5ae3b7f7848c9521727810bea9e9",
	"0055_confirm_accounts_that_predate_verification.sql":              "796a5ff307d09d853d6e667e70ff48ea88c5a447ee25b7853cd6bea985abb26b",
	"0056_webauthn_credentials_uv_evidence.sql":                        "8678fb446589b61087b80bcff9ae451aa6175e796b237cb4b6470a043f6b6bb0",
	"0057_one_credential_per_trigger.sql":                              "7698f88eb510c39ef762cbb14a0812f2dc66b0ba3529bbba4ab9ad7cb62c7c2b",
	"0058_artifact_capability_tokens.sql":                              "1363ffb615a9f130982284ee56e98ae0cd4ec9fe9b54f575232e9ec9aa3636b7",
	"0059_grandfather_teams_that_predate_enforcement.sql":              "263d0061066134b6d1f18a1a84024d45955a75838394e7a09e881ed757708e6c",
	"0060_drop_sources_config.sql":                                     "76be98b3a9504933c18babd162131d0b472b0b64ca2d59ec01f89c5895ddc560",
	"0061_runs_upload_artifacts.sql":                                   "4c13424113010d0a47f81ee24cb661f5a0fb9dcf369e310456688d359cd9096a",
	"0062_drop_sources_secret_ref.sql":                                 "53da4370a8164c46993f543517536b3153bc55352e4c3560d41009fe211b609b",
	"0063_runs_read_tokens_keep_their_logs.sql":                        "af67a5f21d94313d020c1341f0c7cda28bd132e750e4d0662f3b5acfe8965884",
	"0064_audit_events_refuse_rewrites.sql":                            "301084e82fe5d14052cd7361e5ff0f2cfef45f6e03ab4b96bc31732a930ef47c",
	"0065_connector_offline_alerts_can_be_muted.sql":                   "c1f87020b002be2b93f4f268d3fb815ad9291a3f1a9604bb9e2016fbe0fbc1c5",
	"0066_log_usage_remembers_its_own_allowance.sql":                   "efa13a43a5dffb4580f6171635ee00e5d5477332280719f029277c2c451cdd6d",
	"0067_a_narrowed_log_window_waits.sql":                             "f28677d7a57cae09d6bd550aa9f86423ae3ee7df84feb87d2c2cb150314edbee",
	"0068_a_trigger_can_ignore_a_path.sql":                             "3598677e06695159154b5b0b625800d5b21d7e83ab8309d885cc941bc2f36886",
	"0069_the_trail_says_which_credential.sql":                         "026ae13836e957113edb263c7c7842392fa87d4f24122f873a1efbab3ec30b6d",
	"0070_cancelling_puts_a_team_back_where_it_was.sql":                "e8212aa7548617e4ba09ed5f92b60e926d05ce5927d87167e5f65e177891d738",
	"0071_every_user_signed_up_on_the_first_of_january_year_one.sql":   "fae1b2d2d3ed589947c1af3d2d6f9208113910a3952a226951464cba8fe61f0c",
	"0072_a_login_is_a_row_not_a_column.sql":                           "a626e35c0213de78b2e43c148e08c0b40497740a934609bc397db8601a5b6994",
	"0073_a_team_names_the_domain_it_signs_in_from.sql":                "5ebabb898808725f5978f6e5dafc19135a3d90b8105602df4d8917395778a27d",
	"0074_the_directory_is_read_as_somebody.sql":                       "73cffc45df106cb17e1cc066b3383982822f17f1c170fac276130596f8f4a4a2",
	"0075_member_is_not_a_role.sql":                                    "b4c5b756e5ed0328c1f2627bad9e2ec4ab30a085aa762046db6a8d886052f916",
	"0076_a_goodbye_remembers_its_session.sql":                         "509a8b1a83444a6f9e92f5d8c2ffbd2fb37322e867c9b08a53b905e6598e3573",
	"0077_a_connector_remembers_each_run.sql":                          "4c856144f5396c65fb8e2110b20e94e4478dedd92a000195f862ed760651c6d9",
	"0078_an_invite_names_a_role.sql":                                  "69964da9ddb17312dee4e74cc5912652d6cf37d9788681923c39528cc17c303e",
	"0079_an_invite_can_wait_in_a_group.sql":                           "e42f4c2f21c9ec499e6b11c159f6a88338d55ecee367364bf497b6abb9c8dbe4",
	"0080_a_connector_says_whose_machine_it_is.sql":                    "e48850e6060d3beda6c32b6012ea1b1fe05bcfa18323f7b4c8d1cdd272e597f9",
	"0081_a_machine_outside_the_plan_has_a_fortnight.sql":              "7b20c2fda0846cae9168ac5c26012d76f9c6d1f7cefcba42eb5fe6c38987fc8a",
	"0082_a_local_run_is_its_owners_until_shared.sql":                  "978acbdb69350ed4a0ba3dd5a0d67d8d7b60841f7722edcc1bd2b799617d5873",
	"0083_a_machine_signs_in_as_its_person.sql":                        "c8751f98cf5b2fe03a6b4236413b7f71069e5c29b516582a1c2ffbd54024ef93",
	"0084_a_personal_team_is_named_after_its_person.sql":               "99f38ac217c016898e8653c774ec25b6096da4904a8d349e74ebc6503bc22e41",
	"0085_a_run_knows_its_trace.sql":                                   "cac71b96257419dc705e220d30b125e5763dd3415f0e0bac5e713b85bddedeac",
	"0086_a_token_can_belong_to_the_team.sql":                          "f380509411ca8fbeed43174088cb32a411c7dc83dd74bff773da8f83840d99fd",
	"0087_a_run_says_who_started_it_and_what_it_returned.sql":          "4517dd6be741a3f107a5c7397abcbb063e398fcc2d5b9e576dd744db7110544c",
	"0088_a_schedule_can_wait_for_its_last_run.sql":                    "c567778a2769fa7117b09a076f7a6023115a4810b321e902e5db8a25c176ef9d",
	"0089_the_trail_keeps_reads_for_ninety_days.sql":                   "0519d8cbd4a02c01fd4e82a916e65b88aeb174369b98125e87422bdc41277de3",
	"0090_a_workflow_can_come_from_git.sql":                            "d6c4ba8031da60892496b32a228655d9dade4ee5f4ca4120d266a4586d6d2327",
	"0091_a_link_remembers_its_pull_request.sql":                       "f24149de2ba480876c6d4e8363f0f724b9b2d61ce65aff1e2c45278bafb9730d",
	"0092_a_trigger_names_its_last_run.sql":                            "40e5c6d2c99c1c305be5bbb0f142776e0b9039ca1190a5709532cbf50188277f",
	"0093_a_team_chooses_how_long_its_logs_stay.sql":                   "c79b722b8c0c5faf86b0b334b65c65ef2a9bc71c144b4783325c941989ea0dc3",
	"0094_a_first_cluster_starts_a_business_trial.sql":                 "2fcd38c3368fa0b477496dc0b49856e15c11727865da08b6c4571d0d120d4a2a",
	"0095_no_listing_reaches_every_team.sql":                           "e86a03d79f311a682637d7cc678697ba2e83c067d64538596dccb3c41763b626",
	"0096_teams_share_through_an_organisation.sql":                     "23f5876d58334981141b7885c26bcd632a5a5811b1e3f915a1e33ebfacae9ab1",
	"0097_a_trial_is_reminded_once.sql":                                "99b9466aa6500b501747561d3c1fcffb2e9f4250fc8cfdf2eeabd8acbf4b7435",
	"0098_connector_health_is_shared_between_replicas.sql":             "11bde49a8828b2353d2616b8611a3de6e2caa35467add0f8d082b5124cbc700c",
	"0099_a_run_remembers_it_was_stopped.sql":                          "c5f7ef8069472ba07f7ec252456704800547ffea45d4c600d5be56f69b9dec08",
	"0100_adopted_runs_expire.sql":                                     "d6164caa416dda99fb93da21c97ccd4349dde6e8279d2ab161462e421f0c16f6",
	"0101_a_test_sign_in_shows_its_groups.sql":                         "15fbd466ee5e32d79e3adcac993216eb941cecd2008f4c3d69218502d2eb658b",
	"0102_an_oidc_session_keeps_its_refresh_token.sql":                 "75f860c28d90c79a821e3ce87669e76108d87a354a48331f9b7c75db771ddb62",
	"0103_a_run_remembers_it_came_from_the_archive.sql":                "e73b5a6891c97bef86ad47c622b47e731cad9af279574edda24a2084f4f71db0",
	"0104_a_run_knows_which_run_started_it.sql":                        "deb9b9d87229d49a6d0c48110165efdcbfae27f2a282fb045cbe73346b4bc3ab",
	"0105_an_instance_admin_sets_up_oidc_in_the_app.sql":               "48ba7e139899d87a15e4473371c4e4882dfd7658ac9f6e0fb95048578fb7eece",
	"0106_a_queued_run_remembers_the_workflow_it_was_started_with.sql": "67627f639bedf3e246736ae38cce4bf30335c33dbdc5edb7dc4f479c5d6699e0",
	"0107_a_workflow_remembers_when_it_was_last_written.sql":           "0ff2c3e6caa35261c4704818eae34aa2ae3bc7600eee1b5d8a0640b58049970d",
	"0108_a_run_knows_which_step_waits_for_approval.sql":               "99874744a179a6782e7bae1db6c3775b4d280b2dbdb00fcca413583ac91a4806",
	"0109_token_and_usage_views_are_reads_in_the_trail.sql":            "2c737bef004e328acb9b7acd08f59c54c90e4e7e96604dad506ebb7f7b26601c",
	"0110_a_member_can_mute_a_teams_alert_emails.sql":                  "839feb0953bce8ac842c89538308d35a76f54b6c9b6fceb144636dfa6118d078",
	"0111_a_team_limits_how_long_machines_go_without_a_sign_in.sql":    "1842acb7c4ac4e7cbc8e590d93d8d01b9480d3dfcf1aa12f7db302ab4ed88eb6",
	"0112_a_run_keeps_who_approved_or_rejected_it.sql":                 "cafe6bd26e79951a498bd336fab1db47902f526eab2a7aa7471e7596068f7589",
	"0113_a_team_can_be_alerted_when_a_run_waits_for_approval.sql":     "6fe9591af022d8ef730ecf17f0e5ab474bb52f4e33503c68afa1ce73c7662462",
	"0114_people_who_left_a_team_leave_its_groups.sql":                 "2fb9ec2feff1821536c702c1066fbdc7ffa9ab803930d12a87941b2c68b09125",
	"0115_a_deployed_schedule_keeps_its_timezone_and_suspend.sql":      "1828485ddf487f64b200ba47807649039b967d6e36856d8af90ac2961a3bb7ae",
	"0116_an_organisation_can_require_one_sign_on.sql":                 "95285bc8d053705a5f1b9dfbacaaf29bf2e14a8844347d57ccc2ce64b3d31da1",
	"0117_a_deleted_workflow_leaves_its_name.sql":                      "219433697a8b8816f0d4446450180fe2ad6218020c1305d128fb62f30af20fb7",
	"0118_a_removed_member_is_told_once.sql":                           "a6f1c034bfa4bb28c083a66c2d9592ad116dd907caf21a62337c1dc8b92e263c",
	"0119_a_trigger_remembers_its_last_event.sql":                      "51202913c4feb1e6f223da24a6ccc54190fe996b8c9cbb5980fc85945729a865",
	"0120_a_session_ended_by_required_sign_on_says_so.sql":             "39449eafbe639f231854fd4d359372cb84a3683977fcd41178af193c4bfcaeb9",
	"0121_a_run_keeps_who_stopped_it_and_that_it_is_suspended.sql":     "16841a429e4b3dd618c87e7bbc064607aee476c15370feb39e249541f2f7a968",
	"0122_a_deleted_group_takes_its_grants_with_it.sql":                "b763c69339c1d7cbd7c18595b2a03d5a9dd6e4dd58fda2d2be8fe655d0d20b93",
}

// The runtime check in Migrate is the backstop for the same mistake, but it only fires on a boot against a database that already recorded the old hash, which is nobody's laptop.
func TestMigrationsAreImmutable(t *testing.T) {
	migrations, err := load()
	if err != nil {
		t.Fatalf("load the embedded migrations: %v", err)
	}
	found := map[string]string{}
	for _, m := range migrations {
		found[m.name] = m.checksum
	}

	for name, want := range shipped {
		got, ok := found[name]
		if !ok {
			t.Errorf("%s has shipped but is no longer in db/migrations; a migration that has run cannot be withdrawn", name)
			continue
		}
		if got != want {
			t.Errorf("%s shipped with sha256 %s and now hashes to %s.\n"+
				"Applied migrations are immutable: revert the edit and write a new migration instead.", name, want, got)
		}
	}
	for name := range found {
		if _, ok := shipped[name]; !ok {
			t.Errorf("%s is not in the shipped list; add its sha256 in the commit that adds the file", name)
		}
	}
}

// The two refusals in checkHistory, and the ordinary gap that is not one.
func TestCheckHistory(t *testing.T) {
	set := []migration{
		{version: 1, name: "0001_baseline.sql", checksum: "aaa"},
		{version: 2, name: "0002_second.sql", checksum: "bbb"},
	}

	t.Run("everything applied, checksums agree", func(t *testing.T) {
		if err := checkHistory(set, map[int]string{1: "aaa", 2: "bbb"}); err != nil {
			t.Fatalf("a clean history should pass: %v", err)
		}
	})

	t.Run("pending migrations above the database's head", func(t *testing.T) {
		if err := checkHistory(set, map[int]string{1: "aaa"}); err != nil {
			t.Fatalf("2 is pending, not corrupt: %v", err)
		}
	})

	t.Run("an edited migration refuses the boot", func(t *testing.T) {
		err := checkHistory(set, map[int]string{1: "aaa", 2: "edited"})
		if err == nil {
			t.Fatal("a checksum that does not match what was applied must refuse")
		}
		for _, want := range []string{"0002_second.sql", "edited", "bbb"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("the error should name %q, got: %v", want, err)
			}
		}
	})

	t.Run("a forked history refuses the boot and names both versions", func(t *testing.T) {
		// 2 is ours and unapplied while the database is already at 3, so somebody else's 2 went out first.
		err := checkHistory(set, map[int]string{1: "aaa", 3: "ccc"})
		if err == nil {
			t.Fatal("a version skipped below the database's maximum must refuse")
		}
		for _, want := range []string{"migration 2", "version 3"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("the error should name %q, got: %v", want, err)
			}
		}
	})

	t.Run("a database ahead of this binary starts, and says so", func(t *testing.T) {
		var logged bytes.Buffer
		log.SetOutput(&logged)
		t.Cleanup(func() { log.SetOutput(os.Stderr) })

		if err := checkHistory(set, map[int]string{1: "aaa", 2: "bbb", 3: "ccc", 4: "ddd"}); err != nil {
			t.Fatalf("a rollback onto a newer database must not refuse: %v", err)
		}
		for _, want := range []string{"version 4", "up to 2"} {
			if !strings.Contains(logged.String(), want) {
				t.Errorf("the log should name %q, got: %s", want, logged.String())
			}
		}
	})
}
