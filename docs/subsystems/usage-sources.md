# Sources for token magnitude comparisons

The overview divides the displayed token total by a fixed reference value. Text comparisons approximate the length of a particular edition. Quantity comparisons use a count of objects. Each language has its own reference set. The UI stores the reference values and tooltip text together. [Chinese references](../../apps/macos/Resources/token-analogies-zh-CN.json) · [English references](../../apps/macos/Resources/token-analogies-en-US.json) · [Selection](../../apps/macos/Sources/MarroCoreKit/TokenAnalogy.swift)

## Calculation

- Use published Chinese character counts for books and count Han characters in the selected poem or fable. Exclude titles, punctuation and editorial notes from counted extracts. Multiply by 1.5 and round to the nearest whole token.
- For English text, multiply the word count by 4/3 and round to the nearest whole token. For the specified Gutenberg editions, strip the outer START and END license markers, include internal front matter and match words with `[A-Za-z]+(?:[’'-][A-Za-z]+)*`. Omit poem titles. Include fable morals and omit captions.
- For the library model, use 10,000 books at 100,000 tokens each. For the sand model, use spherical grains of diameter 0.5 mm at 60% packing. A cubic metre holds approximately 9.2 billion grains. The dune model applies that density to the top metre of 25% of 9.2 million km².
- Population, collection and star comparisons use the dated count or estimate in the tooltip. These fixed inputs make comparisons reproducible without fetching editions or measurements at runtime.

## Large counts shared by both languages

These comparisons use counts only. The tooltip gives the assumptions for each model.

| Reference | Fixed count | Basis |
| --- | ---: | --- |
| 一天的毫秒数 / milliseconds in a day | 86,400,000 | 24 hours × 60 minutes × 60 seconds × 1,000 milliseconds. |
| 七张扑克牌的组合数 / possible seven-card hands | 133,784,560 | Choose 7 cards from a 52-card deck without jokers. Order does not matter. |
| 每天万步走 50 年的总步数 / 50 years of daily 10,000-step walks | 182,500,000 | 10,000 steps per day × 365 days per year × 50 years. |
| 地月平均距离的米数 / metres from Earth to the Moon | 384,400,000 | [NASA](https://science.nasa.gov/moon/facts/) gives an average Earth–Moon distance of 384,400 km, converted here to metres. |
| 一秒 4K 视频的像素总数 / pixels in one second of 4K video | 497,664,000 | 60 frames at 3,840 × 2,160 pixels each. Each frame is counted separately. |
| 1 GiB 的字节数 / bytes in one GiB | 1,073,741,824 | One gibibyte contains 1,024³ bytes. |
| 80 年的心跳次数 / heartbeats over 80 years | 2,943,360,000 | Assumes 70 beats per minute for 80 years of 365 days each. |
| 一套人类基因组的碱基对数 / base pairs in one human genome | 3,000,000,000 | [NHGRI](https://www.genome.gov/genetics-glossary/Base-Pair) estimates about 3 billion base pairs in one copy of the human genome. |

## English references

| Reference | Fixed value | Basis |
| --- | ---: | --- |
| Pride and Prejudice | 170,011 tokens | [Edition or source](https://www.gutenberg.org/cache/epub/1342/pg1342.txt) |
| Alice’s Adventures in Wonderland | 35,507 tokens | [Edition or source](https://www.gutenberg.org/cache/epub/11/pg11.txt) |
| Frankenstein | 100,145 tokens | [Edition or source](https://www.gutenberg.org/cache/epub/84/pg84.txt) |
| The Adventures of Sherlock Holmes | 139,417 tokens | [Edition or source](https://www.gutenberg.org/cache/epub/1661/pg1661.txt) |
| Moby-Dick | 285,404 tokens | [Edition or source](https://www.gutenberg.org/cache/epub/2701/pg2701.txt) |
| A Tale of Two Cities | 182,107 tokens | [Edition or source](https://www.gutenberg.org/cache/epub/98/pg98.txt) |
| Dracula | 215,168 tokens | [Edition or source](https://www.gutenberg.org/cache/epub/345/pg345.txt) |
| Treasure Island | 91,531 tokens | [Edition or source](https://www.gutenberg.org/cache/epub/120/pg120.txt) |
| The Adventures of Tom Sawyer | 95,536 tokens | [Edition or source](https://www.gutenberg.org/cache/epub/74/pg74.txt) |
| Adventures of Huckleberry Finn | 149,525 tokens | [Edition or source](https://www.gutenberg.org/cache/epub/76/pg76.txt) |
| The Great Gatsby | 64,591 tokens | [Edition or source](https://www.gutenberg.org/cache/epub/64317/pg64317.txt) |
| The Wonderful Wizard of Oz | 52,905 tokens | [Edition or source](https://www.gutenberg.org/cache/epub/55/pg55.txt) |
| Jane Eyre | 249,836 tokens | [Edition or source](https://www.gutenberg.org/cache/epub/1260/pg1260.txt) |
| Wuthering Heights | 155,356 tokens | [Edition or source](https://www.gutenberg.org/cache/epub/768/pg768.txt) |
| Harry Potter and the Sorcerer’s Stone | 102,592 tokens | [Edition or source](https://teacher.scholastic.com/products/paperbacks/pdfs/LEVELEDREADING.pdf) |
| Twinkle, Twinkle, Little Star | 159 tokens | [Edition or source](https://en.wikisource.org/wiki/Rhymes_for_the_Nursery/The_Star) |
| Sonnet 18 | 152 tokens | [Edition or source](https://en.wikisource.org/wiki/Shakespeare%27s_Sonnets_(1883)/Sonnet_18) |
| The Road Not Taken | 192 tokens | [Edition or source](https://en.wikisource.org/wiki/Mountain_Interval/The_Road_Not_Taken) |
| The Fox and the Grapes | 207 tokens | [Edition or source](https://read.gov/aesop/005.html) |
| The Hare and the Tortoise | 261 tokens | [Edition or source](https://read.gov/aesop/025.html) |
| The Lion and the Mouse | 257 tokens | [Edition or source](https://read.gov/aesop/007.html) |
| Encyclopædia Britannica | 58,666,667 tokens | [Edition or source](https://www.guinnessworldrecords.com/world-records/67347-largest-encyclopedia-english) |
| a 10,000-book library | 1,000,000,000 tokens | Calculation above |
| the Library of Congress’s classified book count | 26,000,000 objects | [Edition or source](https://www.loc.gov/static/portals/about/reports-and-budgets/documents/annual-reports/annual-report-fy2025.pdf) |
| Earth’s population | 8,200,000,000 objects | [Edition or source](https://population.un.org/wpp/assets/Files/WPP2024_Key-Messages.pdf) |
| the Milky Way’s star count | 100,000,000,000 objects | [Edition or source](https://science.nasa.gov/universe/exoplanets/our-milky-way-galaxy-how-big-is-space/) |
| the grains in a cubic metre of sand | 9,200,000,000 objects | Calculation above |
| the grains in the top metre of Saharan dunes | 20,000,000,000,000,000,000,000 objects | [Edition or source](https://svs.gsfc.nasa.gov/31321) · [Edition or source](https://ntrs.nasa.gov/api/citations/19880017750/downloads/19880017750.pdf) |

## Simplified Chinese references

| Reference | Fixed value | Basis |
| --- | ---: | --- |
| 红楼梦 | 1,279,500 tokens | [Edition or source](https://read.douban.com/ebook/7835788/) |
| 三国演义 | 889,500 tokens | [Edition or source](https://read.douban.com/ebook/7828900/) |
| 水浒传 | 1,354,500 tokens | [Edition or source](https://read.douban.com/ebook/117582083/) |
| 西游记 | 1,074,000 tokens | [Edition or source](https://read.douban.com/ebook/108054765/) |
| 哈利·波特与魔法石 | 240,000 tokens | [Edition or source](https://read.douban.com/ebook/433895460/) |
| 骆驼祥子 | 204,000 tokens | [Edition or source](https://read.douban.com/ebook/2928915/) |
| 围城 | 358,500 tokens | [Edition or source](https://read.douban.com/ebook/472348229/) |
| 活着 | 138,000 tokens | [Edition or source](https://read.douban.com/ebook/653836448/) |
| 小王子 | 42,000 tokens | [Edition or source](https://read.douban.com/ebook/434574284/) |
| 呐喊 | 129,000 tokens | [Edition or source](https://read.douban.com/ebook/18361552/) |
| 边城 | 78,000 tokens | [Edition or source](https://read.douban.com/ebook/454629608/) |
| 老人与海 | 64,500 tokens | [Edition or source](https://read.douban.com/ebook/515483/) |
| 海底两万里 | 406,500 tokens | [Edition or source](https://read.douban.com/ebook/478988755/) |
| 茶馆 | 48,000 tokens | [Edition or source](https://read.douban.com/ebook/30711914/) |
| 鲁滨逊漂流记 | 264,000 tokens | [Edition or source](https://read.douban.com/ebook/126359275/) |
| 静夜思 | 30 tokens | [Edition or source](https://zh.wikisource.org/wiki/靜夜思) |
| 春晓 | 30 tokens | [Edition or source](https://zh.wikisource.org/wiki/春曉_(孟浩然)) |
| 望庐山瀑布·其二 | 42 tokens | [Edition or source](https://zh.wikisource.org/wiki/望廬山瀑布) |
| 狮子与老鼠 | 146 tokens | [Edition or source](https://zh.wikisource.org/zh-hans/伊索寓言_(林紓)) |
| 龟兔赛跑 | 182 tokens | [Edition or source](https://zh.wikisource.org/zh-hans/伊索寓言_(林紓)) |
| 卖火柴的小女孩 | 1,824 tokens | [Edition or source](https://zh.wikisource.org/wiki/Page:新青年_第6卷第1號.pdf/5) |
| 辞海 | 35,250,000 tokens | [Edition or source](https://paper.people.com.cn/rmrbhwb/images/2020-08/20/07/rmrbhwb2020082007.pdf) |
| 藏书一万册的图书馆 | 1,000,000,000 tokens | Calculation above |
| 中国国家图书馆的图书册数 | 20,370,783 objects | [Edition or source](https://www.nlc.cn/web/dzzn/guotuziyuan/index.shtml) |
| 地球人口 | 8,200,000,000 objects | [Edition or source](https://population.un.org/wpp/assets/Files/WPP2024_Key-Messages.pdf) |
| 银河系恒星数量 | 100,000,000,000 objects | [Edition or source](https://science.nasa.gov/universe/exoplanets/our-milky-way-galaxy-how-big-is-space/) |
| 一立方米沙子的沙粒数 | 9,200,000,000 objects | Calculation above |
| 撒哈拉沙丘表层一米的沙粒数 | 20,000,000,000,000,000,000,000 objects | [Edition or source](https://svs.gsfc.nasa.gov/31321) · [Edition or source](https://ntrs.nasa.gov/api/citations/19880017750/downloads/19880017750.pdf) |
