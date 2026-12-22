# কোন ব্যর্থতা আগে সারাতে হবে

[CI-তে সব নাম ও job](CI.md) · [পরিধি](README.md)। নিচের L নম্বরগুলো d0b49fb-তে। পর্যবেক্ষণ আর সম্ভাব্য কারণ আলাদা। প্রত্যেকটি প্রস্তাব staging-এর জন্য। কোনো guard দুর্বল করে পরীক্ষা সবুজ করা যাবে না।

## P0 · গোপনীয়তা, অনুমতি ও রিলিজ

১. **Redaction** — internal/security/followup_test.go L21 ও scanner_redact11_254_test.go L16,97–103,109–146। তিনটি parent ও ১৭টি child failure-এ assignment boundary, CLI-র সমতুল্য রূপ ও নিরীহ শব্দের contract মেলেনি। গোপন তথ্য বাদ পড়ে যাওয়া এবং বৈধ টেক্সট অকারণে মুছে যাওয়া উভয় ঝুঁকি আছে। বাস্তব তথ্য ফাঁস UNVERIFIED। প্রথমে কৃত্রিম marker দিয়ে scanner, log formatter, Telegram, journal ও provider payload আলাদা মাপতে হবে। token boundary ও option parsing এক জায়গায় এনে প্রত্যাশিত অংশটুকুই বদলায় এবং দ্বিতীয়বার চালালে ফল অপরিবর্তিত থাকে তা পরীক্ষা করতে হবে। ব্যর্থ input লগে ছাপা যাবে না।

২. **Screenshot lock** — internal/tools/screenshot_sensitive_capture_s3_test.go L197–206-এর fixture প্রথম probe-এই কেবল পরিচিত অবস্থা দেয়। screenshot.go L802-এ আগাম lock check পরিচিতির flag ধরে রাখে না। পরের দুই probe-ই অজানা হলে L892 ও sensitive_union.go L94-এর তুলনা প্রথম অবস্থা হারাতে পারে। এটি নির্দিষ্ট ক্রমের ঝুঁকি, live capture leak UNVERIFIED। প্রথম probe-কে pre-union-এ ব্যবহার অথবা পুরো সময়ের সবচেয়ে শক্ত evidence বজায় রাখতে হবে। locked, পরিচিত→অজানা, অজানা→অজানা, cancel ও session পরিবর্তনে কোনো image/file/preview যেন বের না হয়। আলাদা তিনটি no-vision failure-এ screenshot.go L785–803 সচেতনভাবেই আগে থামে। aux_vision_test.go L52, computeruse_test.go L177, ground_sensitive_capture_s4_test.go L589-তে pre-denial হলে শূন্য capture এবং আলাদা post-write failure-এ cleanup প্রমাণ করতে হবে।

৩. **Browser session** — internal/tools/browser_fix3_test.go L113 script marker খোঁজে। marker হারালে আচরণ নষ্ট হয়েছে কিনা জানা যায় না। browser_removewire340_test.go L20–48-এর blockedCtx আর browser_session.go L789–799, browser_shot546.go L25–45-এর unprovenCtx546 ও chosen context একই শর্ত ধরে না। দুই tab, child popup, dialog, hung document ও cancelled navigation দিয়ে production subscription, unsubscribe এবং সঠিক tab-এ readback পরীক্ষা করতে হবে। অন্য tab-এর state দিয়ে PASS হলে release বন্ধ। গোপন field-এ কৃত্রিম marker দিয়ে DOM থেকে history পর্যন্ত অনুপস্থিতি যাচাই।

৪. **Shell ও egress** — internal/tools/egress_s6_test.go L16 warning এবং description-ও দেখে। sandbox_full_214_test.go L89 deny ও environment scrub একত্রে দেখে। inventory থেকে কোন branch ভেঙেছে UNVERIFIED। আলাদা fake executor-এ denied call count শূন্য, অনুমোদিত child-এ synthetic marker অনুপস্থিত, fallback-এ নতুন অনুমতি এবং সতর্কতা মিলবে। সাধারণ ও full দুই mode-এ পরীক্ষা। আসল host-এ destructive fixture চালানো যাবে না। allowlist, redirect ও চূড়ান্ত network destination policy আলাদা পরীক্ষা করতে হবে। পূর্ণ access-এ file read-এর ঝুঁকি কেবল environment scrub দিয়ে দূর হয় না।

৫. **Toolchain** — [ছয়টি scanner finding](CI.md)। compiler পরিবর্তনের পর পুরোনো ও নতুন binary-র provenance আলাদা রাখতে হবে। clean build, scan, rollback rehearsal ছাড়া promote নয়।

## P1 · ব্যবহারকারীকে ভুল ফল দেওয়া বা কাজ আটকে যাওয়া

৬. **ছয়টি provider failure** — internal/model/toolhistory391.go L126–134 tool definition না থাকলে history flatten করে। anthropic.go L584 ও ollama.go L140-এর পথে native tool envelope আশা করা test ভিন্ন contract ধরতে পারে। stream_test.go L485,512,547, provider_test.go L435 এবং model_hardening_test.go L20-তে tool-enabled ও tool-free একই fixture চালিয়ে invalid argument কোথায় প্রত্যাখ্যাত হবে নির্দিষ্ট করতে হবে। images_test.go L15–38 একটি message আশা করে, openai.go L402–410,439–446,502-তে আলাদা user image হতে পারে। mock transport-এ image-এর ক্রম, role, pairing ও একবারই delivery যাচাই। শুধু length পাল্টালে হারানো attachment ধরা পড়বে না।

৭. **Desktop input** — internal/tools/input_test.go L1274 পুরোনো enum ধরে। sensitive_union_j1_test.go L224 নির্দিষ্ট refusal চায়, আগের gate-এও থামতে পারে। registry schema ও backend capability মেলাতে হবে। fake GNOME, KDE ও X11 seat-এ sensitive window, unavailable oracle এবং stale focus দিলে কোনো input dispatch নয়। user-facing কারণ সত্য ও title-মুক্ত হতে হবে।

৮. **Poller ও lock** — cmd/orion/rc11_w3_test.go L513-র আশেপাশের cleanup-এ directory not empty এবং race-enabled 6b9614b-তে internal/session/transcript_lock292_test.go L148 অতিরিক্ত ব্যর্থতা। timing বা goroutine lifecycle সন্দেহ, নিশ্চিত কারণ UNVERIFIED। writer শেষ হওয়া পর্যন্ত join, controlled clock দিয়ে ক্ষণস্থায়ী ও স্থায়ী lock পৃথক করা, parallel temp directories এবং shuffled race run দরকার। এই test দিয়ে laptop/VM-এ একাধিক poller চলছে বলা যায় না।

৯. **Budget** — internal/tools/defer_grep_test.go L83–106-তে wire 3292 থেকে 2913, কমেছে 379, লক্ষ্য 2892-এর নিচে। এটি model.CountTokens-এর স্থানীয় অনুমান। পরীক্ষাটি পাস করতে আরও অন্তত ২২ কমাতে হবে। provider-এর billed token UNVERIFIED। অনুমতি ও safety-র ভাষা রেখে পুনরাবৃত্তি কমাতে হবে। internal/core/browserbudget314.go L87–104-এর সাধারণ browser counter মূল ও subagent গোনে, side বাদ দেয়। agent.go L1453,1537-এর সাধারণ হিসাবের পাশাপাশি একই task ID-তে main, selector, vision, extraction, compaction, retry ও child usage একবার গুনতে হবে। প্রতিটি leg-এর আগে reserve, শেষে reconcile, usage না পেলে unknown। provider cache hit দিয়ে মোট ব্যবহারের সীমা বাড়বে না।

## P1 · রাতের নতুন regression ও নথি

১০. **Makefile** — [1303b26](https://github.com/irfan420x/orion-agent/commit/1303b266787a0d639106a9fbde0482622a221ef9) তারিখ যাচাই বদলায়। Makefile L1013 বনাম rc25_makefile_test.go L1355–1386। L1380-এর পুরোনো literal-এর exact line match parent-এ ১, পরিবর্তনের পরে ০, fork-এও ০। [CI](CI.md) কলাম ৫ ও ৭-এ failure শুরু। calendar validation রাখা উচিত। valid date, invalid date, leap day ও অনুপস্থিত provenance-এ generated manifest এবং exit status পরীক্ষা করতে হবে। অন্য ldflags failure সব run-এ নেই, স্থায়ী সমাধান UNVERIFIED। 2d959bc-তে install.sh executable হওয়া এবং পরের inventory-তে executable failure না থাকা ইতিবাচক।

১১. **Docs truth** — README.md L8–9,112,120,140-এ 5352, 5348/0/4, 42/42 বর্তমান ফলের সঙ্গে মেলে না। readme_counts_test.go L491 এবং docs_truth_test.go L210 বনাম internal/tools/caps.go L32,89। সংখ্যা ও সীমার ভাষা একই machine-readable artifact থেকে তৈরি করতে হবে। historical baseline-এ SHA, current status-এ run link রাখতে হবে। test দিয়ে শব্দের নির্দিষ্ট বিন্যাসের বদলে অর্থ, একক ও সীমা যাচাই করতে হবে।
