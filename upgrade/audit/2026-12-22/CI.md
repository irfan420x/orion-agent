# রাতের CI ফলাফল

[পরিধি ও রায়](README.md) · উৎস upstream push workflow, সময় SGT commit time। নির্বাচিত লগ, সব push নয়। R মানে race-enabled suite, T সাধারণ। শেষ তিনটি সংখ্যা top-level pass / fail / skip। Subtest পুনরায় যোগ করা হয়নি।

|কলাম|Commit|Run ও job|পাস|ব্যর্থ|বাদ|
|---|---|---|---:|---:|---:|
|1T|66c6ff7|[50791827955 / 156743690185](https://github.com/irfan420x/orion-agent/actions/runs/50791827955/job/156743690185)| 5322 | 23 | 5 |
|2T|29f05ee|[50796767979 / 156760511275](https://github.com/irfan420x/orion-agent/actions/runs/50796767979/job/156760511275)| 5324 | 23 | 5 |
|3T|6b9614b|[50875708383 / 157033906089](https://github.com/irfan420x/orion-agent/actions/runs/50875708383/job/157033906089)| 5334 | 23 | 64 |
|4R|6b9614b|[50875708383 / 157033906208](https://github.com/irfan420x/orion-agent/actions/runs/50875708383/job/157033906208)| 5333 | 24 | 64 |
|5T|008b5c8|[50896323770 / 157105153366](https://github.com/irfan420x/orion-agent/actions/runs/50896323770/job/157105153366)| 5348 | 23 | 64 |
|6R|008b5c8|[50896323770 / 157105153525](https://github.com/irfan420x/orion-agent/actions/runs/50896323770/job/157105153525)| 5346 | 25 | 64 |
|7T|1303b26|[50898143675 / 157111382680](https://github.com/irfan420x/orion-agent/actions/runs/50898143675/job/157111382680)| 5347 | 25 | 64 |
|8R|1303b26|[50898143675 / 157111382689](https://github.com/irfan420x/orion-agent/actions/runs/50898143675/job/157111382689)| 5346 | 26 | 64 |
|9T|3512889|[50919754348 / 157185230972](https://github.com/irfan420x/orion-agent/actions/runs/50919754348/job/157185230972)| 5364 | 24 | 64 |
|10T|a0c7578|[50920826985 / 157188839586](https://github.com/irfan420x/orion-agent/actions/runs/50920826985/job/157188839586)| 5365 | 24 | 64 |

## ব্যর্থতার তুলনা

F মানে inventory-তে ওই top-level নাম ব্যর্থ। ড্যাশ মানে ব্যর্থতার তালিকায় নেই। বাদ পড়া বা তখনো তৈরি না হওয়া পরীক্ষাও হতে পারে।

|Test|1|2|3|4|5|6|7|8|9|10|
|---|---|---|---|---|---|---|---|---|---|---|
|TestAnthropicInvalidToolCallJSONErrors|F|F|F|F|F|F|F|F|F|F|
|TestAnthropicMergesConsecutiveToolMessages|F|F|F|F|F|F|F|F|F|F|
|TestAnthropicToolResultConversion|F|F|F|F|F|F|F|F|F|F|
|TestBrowserGuardSecretEscapeFix3Scripts|F|F|F|F|F|F|F|F|F|F|
|TestBrowserRemoveWire340HangBlanksAndUnsubscribes|F|F|F|F|F|F|F|F|F|F|
|TestDeferGrepWireSizeDrops|F|F|F|F|F|F|F|F|F|F|
|TestDocsTruthSizeCaps|F|F|F|F|F|F|F|F|F|F|
|TestEgressS6FallbackAndDisabledWordingNamesEgress|F|F|F|F|F|F|F|F|F|F|
|TestInputFrameworkIntegration|F|F|F|F|F|F|F|F|F|F|
|TestInputXdotoolOnlySensitiveRefusesAllOps|F|F|F|F|F|F|F|F|F|F|
|TestMakefileInventoryProvenanceSubstitution|–|–|–|–|–|–|F|F|F|F|
|TestMakefileLdflagsProvenanceNeverFalseGreen|–|–|–|–|–|–|F|F|–|–|
|TestOllamaInvalidToolCallJSONErrors|F|F|F|F|F|F|F|F|F|F|
|TestOllamaRequestSendsObjectArguments|F|F|F|F|F|F|F|F|F|F|
|TestOpenAIContentWithImage|F|F|F|F|F|F|F|F|F|F|
|TestReadmeCounts|F|–|F|F|F|F|F|F|F|F|
|TestRedactAssignmentWordBoundary|F|F|F|F|F|F|F|F|F|F|
|TestRedactSecretsProgramCLITwins254|F|F|F|F|F|F|F|F|F|F|
|TestRedactSecretsProgramCLITwins254Innocents|F|F|F|F|F|F|F|F|F|F|
|TestRootShellScriptsExecutable|F|F|F|F|F|F|F|F|–|–|
|TestSandboxFullModeDenylistAndScrubUnchanged|F|F|F|F|F|F|F|F|F|F|
|TestScreenshotLockUnknownPostDowngradeDiscards|F|F|F|F|F|F|F|F|F|F|
|TestScreenshotNoVisionDenialDeletesFinal|F|F|F|F|F|F|F|F|F|F|
|TestScreenshotNoVisionRouteDeniesAfterCapture|F|F|F|F|F|F|F|F|F|F|
|TestScreenshotVisionGateRefused|F|F|F|F|F|F|F|F|F|F|
|TestTranscriptAppendWaitsForBriefLock|–|–|–|F|–|F|–|F|–|–|
|TestW3DaemonAndTelegramPollGatePrompts|–|F|–|–|–|F|–|–|F|F|

সন্ধ্যা ১৯:৩৫-এর সঙ্গে শেষ সাধারণ run-এর 22টি নাম মেলে। রাতের আগের লাল format gate থেকে কোনটি তখনই ভাঙা ছিল জানা যায় না। ০৪:৫১ → ০৫:০১ ব্যবধানের দুই নতুন নামের একটি পরেও থাকে। ০৬:৫৬ ও ০৭:০৩ একই ২৪টি নাম। Race job-এ test ব্যর্থ হলেই data race প্রমাণ হয় না।

## সমতুল্য runtime-এর শেষ নমুনা

[50920826985](https://github.com/irfan420x/orion-agent/actions/runs/50920826985) · a0c7578faa4b2831760b69499dfe493cda702ee5 · .github/workflows/ci.yml L376,433,483,533,595,659। build 157188838932, format 157188839474, vet 157188839727 পাস। Test job 157188839586-তে ৪২টির ৩৭ package পাস। root, cmd/orion, internal/model, internal/security ও internal/tools ব্যর্থ। Subtests 3010/19/0। Race 157188839583 সংগ্রহের সময় চলছিল, চূড়ান্ত ফল UNVERIFIED।

[vulncheck 157188839368](https://github.com/irfan420x/orion-agent/actions/runs/50920826985/job/157188839368) ব্যর্থ। লগ অনুযায়ী Go 1.27.4 standard library-তে GO-2026-7052, GO-2026-7051, GO-2026-7049, GO-2026-7039, GO-2026-7038, GO-2026-7037। লগে সংশোধিত সংস্করণ 1.27.5। স্থানীয় binary-তে প্রভাব UNVERIFIED। একই সংশোধিত toolchain-এ CI ও release পুনর্নির্মাণ, scanner পুনরায় চালনা এবং digest মিলানো আবশ্যক।

২০:০৫ থেকে ০৩:০১-এর মধ্যে skipped ৫ → ৬৪। 340eb5b all-skip ফলকে লাল করে, একে ৫৯টি নতুন skip-এর কারণ বলা যায় না। tools/testinventory/main.go L867–871,962–985 থেকে aggregate পাওয়া যায়। sanitized case ID ও কারণ পৃথক করে সংরক্ষণ, base/head একই runner image-এ একই seed দিয়ে পুনরায় মাপা দরকার। বাদ যাওয়া critical test release আটকাবে।

## Fork sync-এর পরের upstream ফল

[a917ffa job 157194095491](https://github.com/irfan420x/orion-agent/actions/runs/50922394115/job/157194095491)-এ 5366/24/64। সংখ্যা একই হলেও ২৪টির মধ্যে ২৩টি নাম মেলে। TestW3DaemonAndTelegramPollGatePrompts-এর বদলে TestOffsetNoDoubleExecutionAfterRelease ব্যর্থ। update পুনরায় এলে একই কাজ দুবার হচ্ছে কি না fake poller, restart ও acknowledgement timing দিয়ে যাচাই করতে হবে। Live duplicate execution UNVERIFIED। Build, format ও vet পাস, vulncheck ব্যর্থ, race সংগ্রহের সময় চলছিল।
