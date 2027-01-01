# Orion external audit · ২১ ডিসেম্বর ২০২৬

[Update review of f44d2812](f44d2812/README.md) · The Telegram guard is now integrated. The earlier patch is historical.

[Follow-up engineering review of 80caf146](80caf146/README.md) · [Proposed Telegram patch](80caf146/telegram-claim.patch)

**রায় — স্থিতিশীল রিলিজের অনুমোদন দেওয়া যাচ্ছে না।** প্রধান বাধা তিনটি। বর্তমান CI পরীক্ষাগুলো চালানোর আগেই থেমে যাচ্ছে। ব্রাউজারে সঠিক ট্যাব ও অ্যাকাউন্টের অবস্থা নিশ্চিত করার ঘাটতি আছে। আর মালিকের মোট টোকেন সীমা ও সাধারণ browser counter ভিন্ন খরচ গোনে।

## প্রমাণ থেকে সিদ্ধান্ত

- [১৫টি upstream job-এর লগ](CI.md) একই formatting সমস্যা দেখায়। কত পুরোনো Go test সত্যিই ব্যর্থ হচ্ছে তা এখনো **UNVERIFIED**। ৫,৩৫৩টি test declaration গোনা হয়েছে।
- [তিনটি পুরোনো commit](CI.md) আলাদা event subscription সরিয়েছিল। বর্তমান কোডে তিনটিই ফিরেছে। ভবিষ্যতে production connection দিয়ে একসঙ্গে সেগুলো পরীক্ষা করতে হবে।
- [ব্রাউজার ও ডেস্কটপ](CONTROL.md) — Firefox-এর paced input, Chromium extraction, dialog ও owner-code ব্যবস্থা আছে। Chrome-এ লগইন করা সেশন দিয়ে পুরো কাজ সম্পন্ন হওয়ার প্রমাণ নেই। ভিডিওর শিরোনাম মিললেও গান চলার প্রমাণ বাকি।
- [খরচ](COST.md) — ডিফল্ট system ও personality অংশ মিলিয়ে ৭,৭৮৯ বাইট। Orion-এর নিজস্ব অনুমানে ১,৭৭৬ টোকেন। সক্রিয় টুল ও provider-এর আসল হিসাব আলাদাভাবে মাপতে হবে।
- [নিরাপত্তা](SECURITY.md) — sandbox সব পরিবেশে বন্ধ থাকে এমন দাবি এই সংস্করণে সঠিক নয়। মালিকের পছন্দ আর বাস্তবে কার্যকর isolation আলাদা দেখাতে হবে।
- [১৯টি অগ্রাধিকারভিত্তিক ফল](FINDINGS.md) — অনুমোদন, পুরোনো প্রসঙ্গ, Telegram, টুল নির্বাচন, crash recovery ও deploy-এর প্রমাণ এবং পরবর্তী পরীক্ষা।
- [ছয়টি প্রকল্পের তুলনা ও লাইসেন্স](RESEARCH.md) · [মালিকের কাজভিত্তিক পরীক্ষা](ACCEPTANCE.md) · [বাস্তবায়ন, টিম ও রিলিজ](RELEASE.md)

## সবচেয়ে ছোট নির্ভরযোগ্য পথ

প্রথমে formatting আলাদা করে ঠিক করে প্রকৃত ব্যর্থতার তালিকা তুলুন। এরপর প্রতিটি কাজের পরিচয়, বাজেট, অনুমতি, ফল যাচাই ও একটি Telegram বার্তা একসঙ্গে চালু করুন। আবহাওয়া ও Downloads দিয়ে সেই পথের প্রমাণ নিন। তারপর Firefox, DDG ও live title। সঠিক ট্যাব ধরে রাখতে পারলে তবেই login ও subscription-এর জটিল কাজ। Pending cancellation থাকলে মালিককে কার্যকর হওয়ার তারিখ জানাতে হবে। Free দেখানোর আগে একই অ্যাকাউন্টের নতুন প্রমাণ লাগবে।

## Evidence key and scope

Source references resolve against [fork 55a0eebbdf35f1d18ca5a65b3adfcfd3f49ce14c](https://github.com/irfanpc420/orion-agent/tree/55a0eebbdf35f1d18ca5a65b3adfcfd3f49ce14c), indexed tree 2b69b3557f3d00c78d31c9cecb1726ab788491ea, runtime baseline [f4cc692349e9d19ec96d06c83da2ff74de1a8276](https://github.com/irfan420x/orion-agent/commit/f4cc692349e9d19ec96d06c83da2ff74de1a8276). Paths use C/ for internal/core/, T/ for internal/tools/, M/ for internal/messaging/ and P/ for internal/permissions/. Line numbers are one-based. Source behavior, CI observations, owner reports and proposed acceptance tests have different evidentiary weight. Risk scenarios are engineering inferences. All incident-specific causal attributions without matching traces, live results and proposed outcomes remain **UNVERIFIED**.

The reviewed fork contains 1,648 indexed paths before this addendum. [Earlier inventory](../README.md) covers the 1,620 underlying paths including 437 tool paths. New analysis adds targeted source tracing, independent counting, CI and history checks and primary-source comparisons. This is not individual semantic sign-off on every line. No laptop, VM, running Orion, private staging environment or deployed binary was inspected. No runtime change, live subscription action, upstream write or deployment. These documents take precedence over earlier recommendations where the owner's newer constraints differ.
