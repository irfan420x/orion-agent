# পরের কাজের ক্রম

[পরিধি](README.md) · [ব্যর্থতার ভিত্তি](FINDINGS.md) · [পরীক্ষার প্রমাণ](CI.md)। নিচের design ও সীমাগুলো প্রস্তাব। সব live case **UNVERIFIED**।

## P0 · প্রথমে নির্ভরযোগ্য ভিত্তি

১. Atlas feature promotion স্থগিত রাখবেন। Nova প্রথমে toolchain, redaction, lock, shell ও browser context নিয়ে আলাদা পরিবর্তন করবেন। Vega একই parent ও candidate-এ একই fixture, seed ও runner দিয়ে পার্থক্য দেখাবেন। নতুন fail, অজানা critical skip বা অসম্পূর্ণ report আটকে দেবে। test-only drift আলাদা commit। কেবল পুরোনো assertion সরানো চলবে না।

২. CI ও provenance-এর কাজ সীমাবদ্ধ রাখুন। internal/version/version.go L41–81 এখন revision fallback ও dirty চিহ্ন দেখাতে পারে। internal/sandbox/cmd/launcher/main.go L41–48-এর version path এবং tools/deploymanifest/main.go L404,450 release যাচাইয়ে সহায়ক। এগুলো দিয়ে চলমান process-এর পরিচয় প্রমাণ হয় না। Clean checkout-এর একই candidate থেকে build করে signed manifest, binary digest, CLI ও startup banner মিলিয়ে নিন। আগের পরিচিত ভালো binary দিয়ে rollback rehearsal করুন। laptop ও VM-এ একটিমাত্র poller-এর জন্য shared lease, মেয়াদ শেষের পরে পুরোনো writer প্রত্যাখ্যান এবং 409 হলে automatic takeover বন্ধ। planned restart ও unexpected exit আলাদা করুন।

৩. প্রতি পরিবর্তনে প্রথম run-এ ক্ষুদ্র reproducible case, দ্বিতীয়তে সংশ্লিষ্ট package, তৃতীয়তে সম্মিলিত candidate-এর full ও race parallel। বারবার একই failure হলে আগে কারণ লিখুন। merge queue-তে sibling change দুটির test একযোগে চালান। পুরো ফাইল কপি নয়। Vega স্বতন্ত্র ফল দেবেন, Atlas পরীক্ষিত SHA-ই promote করবেন। Lyra fixture ও evidence রক্ষণাবেক্ষণ করবেন। Exit পেতে build, vet, format, full, race, scanner সব সবুজ এবং skip ব্যাখ্যাত হতে হবে।

## P1 · ব্যবহারকারীর কাজ শেষ করা

**Browser** — 1034627-এ internal/tools/browser_session.go L408–413 ও browser_verify690.go L26–32 standalone default PASS-এ snapshot ফেরানো বন্ধ করে। explicit limit বা failure-এ dump থাকে। এতে পরের history কমতে পারে। verifier-এর সত্যতা বদলায়নি। browser_session.go L275,1087-এর প্রথম context নির্ভরতা যাচাইয়ের জন্য উল্টো ক্রমে দুই tab খুলে পরীক্ষা করুন। dedicated persistent profile, একটি দীর্ঘস্থায়ী CDP বা BiDi session এবং task-এ profile, tab, document generation ও origin বেঁধে দিন। redirect বা child target এলে নতুন করে bind করুন। dialog, auth ও file chooser আলাদা event হিসেবে ধরুন। মানুষের মতো mouse চলা login proof নয়।

একই origin-এ সাধারণ search, scroll ও read-এর জন্য সীমিত grant। destructive submit-এর আগে account, effect ও মেয়াদ দেখিয়ে একবার নতুন অনুমতি। OTP সরাসরি local secure handoff-এ, model/chat/history-তে নয়। Telegram-এ পাঠালে retention থাকতে পারে। account-এর পরিচয়, বর্তমান plan, renewal এবং refresh করা entitlement আলাদাভাবে পড়ুন। pending cancellation-কে Free বলবেন না। timeout হলে readback ছাড়া আবার submit নয়। spoof, negation, অন্য frame, stale tab ও অন্য account-এর fixture-এ false PASS শূন্য।

**Weather** — 1034627 ও c35e67a-তে internal/core/weather663.go L757–839,878–923,999 থেকে city, date ও percentage filtering উন্নত। L795–797-এ একই লাইনে চাওয়া দিন ও অন্য দিন থাকলে এই check একা তা বাদ দেয় না। দুই দিনের শতাংশ পাল্টে, বাংলা অঙ্ক, একই নামের দুই শহর ও মধ্যরাত দিয়ে regression test চাই। ভুল ফল ঘটেছে কি না UNVERIFIED। নির্দিষ্ট location/timezone/date/metric-এর structured value ছাড়া সংখ্যা দেবেন না।

**Cost** — [পুরোনো পুনর্গঠন](../COST.md)-এর উৎস agent.go, agent_state.go, personality.go ও internal/model/types.go অপরিবর্তিত। default system ৭,৭৮৯ bytes, স্থানীয় অনুমান ১,৭৭৬। [CI](CI.md) ও defer_grep_test.go L83–106 অনুযায়ী core schema fixture ২,৯১৩। দুই আলাদা অনুমানের যোগ ৪,৬৮৯। এটি কেবল planning estimate। skills, recall, history, images, provider framing ও retries অতিরিক্ত। prefix-এর প্রথম পরিবর্তিত অংশ ও byte count মাপুন, content বাদ দিন। cache cold/warm আলাদা। deterministic read-এ অপ্রয়োজনীয় selector ও দ্বিতীয় model call বাদ দিন। জটিল ক্ষেত্রে planner শুধু পরবর্তী অসমাপ্ত শর্তটি নেবে। 400-এ একই request পুনরাবৃত্তি নয়, 429-এ সীমাবদ্ধ অপেক্ষা, 402-এ owner decision। provider থামলেও যাচাইকৃত evidence স্থানীয়ভাবে বাংলায় পৌঁছাতে হবে।

**Desktop** — GNOME Wayland-এ portal অনুমতি ও AT-SPI capability আগে যাচাই, KDE-তে KWin adapter, X11-এ সঠিক display ও focus, Windows-এ ভবিষ্যৎ UI Automation adapter। internal/tools/ground_atspi.py, ground_kwin.py, input_kwin.py ও portal_screenshot.py এই diff-এ অপরিবর্তিত। common Go core-এ task, policy, expiry ও evidence। adapter কেবল observe, act, readback। অজানা seat-এ blind typing নয়। মালিককে না জানিয়ে দৃশ্যমান app launch নয়। window পাওয়া, সঠিক folder খোলা ও audio playback তিনটি আলাদা প্রমাণ।

**Task** — internal/messaging/telegram_stream.go L1130–1152 এবং session, model ও security package অপরিবর্তিত। প্রতি task-এ একটি message ID, progress edit এবং terminal edit। permission UI আলাদাভাবে গুনুন। crash বা abort-এর পর journal terminal না হলে readback করুন। read, no-effect, mutation, verified, blocked, failed, unknown আলাদা রাখুন। verified ছাড়া সমাপ্তির দাবি নয়। memory write আলাদা অনুমতিতে। একই ব্যর্থ tool ও argument পুনরায় এলে নতুন evidence ছাড়া থামুন। Bengali render, literal Markdown, stale reply এবং শুধু token/cache footer সরাসরি Telegram-এ যাচাই করুন।

## P2 · মালিকের হাতে ছাড়ার শর্ত

[সম্পূর্ণ workbook](../ACCEPTANCE.md) অনুযায়ী আলাদা cold ও warm ফল রাখুন। প্রথমে synthetic account। আসল cancellation বারবার নয়। সাধারণ কাজ প্রতি পরিবেশে ৫ cold ও ৫ warm trial প্রস্তাব করছি। প্রতিটি trial-এ প্রমাণ ও সীমা মিলতে হবে। median ভালো হলেও কোনো false success গ্রহণযোগ্য নয়।

|কাজ|প্রমাণ|প্রতি কাজ all-in token|
|---|---|---:|
|আবহাওয়া|সঠিক শহর, দিন, একক ও উৎস|<15000|
|বাংলা গান|সঠিক media, playing ও দুই সময়ে position বৃদ্ধি। শুনতে পাওয়া আলাদা|<25000|
|DDG|একবার query, একই active tab-এর results ও title|<25000|
|login ও cancel|account, একবার effect, refresh করে renewal ও plan|<60000 অনুমোদিত grace|
|screenshot|fresh অনুমোদিত ছবি ও delivery receipt|<15000|
|Downloads ও Firefox|সঠিক folder ও visible window আলাদা পরীক্ষা|প্রতিটি <15000|

প্রতি ফলের সঙ্গে SHA, binary digest, OS/session, adapter, model, cache অবস্থা, মোট ও side usage, step, permission count, terminal state এবং redacted evidence ID থাকবে। কোনো sensitive screenshot, message body বা credential নয়। ফল না পাওয়া পর্যন্ত স্থিতিশীলতার দাবি নয়।
