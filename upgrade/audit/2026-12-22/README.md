# Orion পুনঃঅডিট · ২২ ডিসেম্বর ২০২৬

**রায় — স্থিতিশীল রিলিজ আটকে রাখুন।** রাতের সবচেয়ে বড় অর্জন হলো CI এখন কোথায় ব্যর্থ হচ্ছে তা মাপা যায়। Core-এর বড় তিনটি ব্যবহারিক দাবির মধ্যে ব্রাউজার ফলের দৈর্ঘ্য ও আবহাওয়ার তথ্য বাছাইয়ে পরিবর্তন আছে। ডেস্কটপে কাজ সম্পন্ন করার নতুন প্রমাণ নেই। নিরাপত্তা আর ফল যাচাইয়ের পরীক্ষা ব্যর্থ থাকা অবস্থায় owner-এর account বা desktop-এ unattended কাজ চালানো অনুমোদনযোগ্য নয়।

[CI ও ১০টি job-এর তুলনা](CI.md) · [১১টি সমস্যা ও সংশোধনের উপায়](FINDINGS.md) · [বাস্তব কাজ ও রিলিজ পরিকল্পনা](PLAN.md) · [প্রতি ফাইলের তালিকা](coverage.csv)

## ঠিক কত কাজ হয়েছে

সব সময় Singapore UTC+8। [আগের fork audit](https://github.com/irfanpc420/orion-agent/commit/3f1c92ee277c1c8917354501a6e980ed3b889110) ২১ ডিসেম্বর ১৫:৫৭:৪৭। তার পরে প্রথম upstream commit 4e3bb64 সন্ধ্যা ১৯:১১:০৯, আগের audit import। ২২ ডিসেম্বর ০৭:০৩:০২ পর্যন্ত [upstream](https://github.com/irfan420x/orion-agent/commit/a0c7578faa4b2831760b69499dfe493cda702ee5)-এ ১৫৮টি commit। ০৭:০৮:৪৪-এ [fork merge](https://github.com/irfanpc420/orion-agent/commit/d0b49fb381052b83ebca160a7964c520baed6b35) আলাদা একটি। upstream-এর সঙ্গে এই fork snapshot-এর পার্থক্য কেবল upgradeplan.md। তাই upstream CI সমতুল্য runtime-এর প্রমাণ। fork-এ আলাদা সফল run UNVERIFIED।

গণনা পুনরাবৃত্তির জন্য fork merge-কে F ধরে git rev-list --count 3f1c92e..F^2 ও git diff --numstat 3f1c92e F ব্যবহার করুন, F-এর জায়গায় পূর্ণ SHA বসান। একই ফাইল বারবার বদলালেও একবার গোনা হয়েছে।

|অংশ|ফাইল|যোগ|বাদ|
|---|---:|---:|---:|
|Go পরীক্ষা|11|9311|61|
|internal/core ও internal/tools-এর পরীক্ষাবহির্ভূত অংশ|3|304|56|
|version, sandbox launcher, deploymanifest, testinventory|4|2502|8|
|workflow, Makefile, installer, ignore|4|1699|75|
|নথি|4|33|12|
|মোট|26|13849|212|

যোগ হওয়া লাইনের ৬৭.২% পরীক্ষা, ২.২% সরাসরি core/tools। এটি সময় বা মানের পরিমাপ নয়। ১৯:৫০:৩২-এর c35e67a-এর পর git log c35e67a..a0c7578 -- internal/core internal/tools খালি, ওই সময়ের ১৪৯টি commit অন্য অংশে। ১৫৬টি subject-এ Nova, Atlas review লেখা আছে। স্বাধীন পর্যালোচনা, Vega PASS বা deployment-এর প্রমাণ হিসেবে subject গণ্য করা হয়নি।

## কী আবার পরীক্ষা করেছি

- F-এর ১,৬৬৬ tracked file প্রত্যেকটির bytes দিয়ে Git blob ID মিলেছে। ১৭,৪৯৩,৭৪৫ bytes, splitlines অনুযায়ী ৪৩০,৪৩৫ line। ৩৭৭টি non-test Go file-এ ১৮৪,৩৩১ line, ১,১৬৩টি Go test file-এ ২২১,৯৭১। non-test-এ সহায়ক CLI-ও আছে। লাইনের শুরুতে func Test নামের ৫,৪৬১টি declaration, [CI](CI.md)-তে ৫,৪৫৩ top-level terminal result। build selection ও signature মিলিয়ে বাকি আটটির পরিচয় UNVERIFIED।
- internal/tools-এর ৪৩৯টি ফাইলের মধ্যে ১৩০ non-test Go, ২৯৮ test Go, ৬ Python ও ৫ JSON। coverage.csv-তে method-এর অবস্থান static index হিসেবে আছে। runtime-এ সক্রিয় tool-এর সংখ্যা নয়। registry.go L188,237,297,316,338-এর registration, exposure ও execution আলাদা করে দেখতে হবে।
- স্থানীয়ভাবে ৯টি Python AST, ৭ JSON, ২ SVG XML, এক workflow YAML parse, ৩ shell script ও ৬ workflow run block-এ bash -n এবং আগের audit থেকে git diff --check পাস। এগুলো syntax ও integrity পরীক্ষা। প্রতিটি লাইনের অর্থের manual review বা সব tool চালানোর দাবি নেই।
- স্থানীয় Go compiler ও gofmt পাওয়া যায়নি। নতুন Go suite নিজে চালাইনি। GitHub Actions-এর প্রকৃত job history ও failure inventory যাচাই করেছি। laptop, staging এবং bot-এ সব live ফল **UNVERIFIED**। নতুন upstream a917ffaf6f960ba8add28d40ea707e3f633be1b2-তে আরও দুই commit, install.sh ও install_ldprov813_test.go বদলেছে। [আলাদা run](https://github.com/irfan420x/orion-agent/actions/runs/50922394115) fork-এর হিসাবে যোগ করিনি।

## আগের audit কীভাবে পড়বেন

আগের [CI](../CI.md)-র format blocker 4c865f0 ও 9542129-এর পর বর্তমান run-এ আর নেই। [আগের ফল](../FINDINGS.md)-এর browser output, weather, banner ও release অংশে এই নতুন প্রতিবেদন অগ্রাধিকার পাবে। [তুলনামূলক গবেষণা](../RESEARCH.md), [নিরাপত্তা](../SECURITY.md), [control design](../CONTROL.md), [খরচ](../COST.md) ও [acceptance](../ACCEPTANCE.md) আগের তারিখের reference। বাইরের প্রকল্পগুলোর নতুন সংস্করণ এই পুনঃপরীক্ষায় মূল্যায়ন করা হয়নি।
