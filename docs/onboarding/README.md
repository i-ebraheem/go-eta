# The newcomer guide

`go-eta-guide.html` is a guide to this repository for someone who knows nothing about ETA, this code or much Go. It has concept chapters, a metro map with one station per file, every file with notes beside its lines, quizzes, search and a glossary.

## Open it

Clone the repository, or download `go-eta-guide.html`, and open it in a browser. It is one self-contained page that works offline and keeps your progress in that browser. GitHub shows HTML files as source, so reading it there does not work.

## Update it

The page is generated. **Do not edit `go-eta-guide.html` by hand.** When you change a file of the repository, update the guide in the same change:

1. Edit its notes in `notes/`, and reread the notes around the change and the chapters that mention it. A passing build shows the guide is complete, not that it is still true.
2. Build, then check. All commands run from the repository's root and need `git` and Node 24.

```
node docs/onboarding/build.mjs --strict
node docs/onboarding/chapters/verify/snippets.mjs   # quoted code and links to lines
node docs/onboarding/chapters/verify/compare.mjs    # the chapters' JavaScript against the Go code (needs go)
node docs/onboarding/shell/browser-check.mjs        # the page in headless Chrome
```

The browser check uses the Chrome named by `CHROME`, or one found on `PATH`. Its screenshots go to a temporary folder, or to `SHOTS` if set; look at them after a change to the map or the layout.

The guide covers the files git tracks plus new ones git does not ignore, as they are on disk. It leaves out this folder and the `CLAUDE.md` files.

| Path | What it holds |
|---|---|
| `notes/` | one JSON file per repository file, `/` in its path written as `__` |
| `chapters/` | the concept chapters, HTML fragments numbered in reading order |
| `shell/` | page template, styles, script, glossary, fonts |
| `build.mjs` | builds the page; its `ORDER` list is the reading order |
| `check.mjs` | validates the notes |

A **new file** needs a notes file and a place in `ORDER` in `build.mjs`. A new station on the map is also listed by hand in `MAP` in `shell/app.js`, and the package map in `chapters/04-architecture.html` lists files with their line counts. Line numbers quoted in chapters and notes move when code does.

## The notes format

```
{
  "path": "amount.go",
  "title": "a short human title",
  "summary": "2 to 4 sentences: what the file is for",
  "before": ["0 to 4 things to know first"],
  "segments": [
    { "from": 1, "to": 12, "title": "short label", "note": "the explanation",
      "why": "optional: the reason for the design",
      "watch": "optional: a trap or subtle point",
      "go": "optional: the Go feature met here",
      "lines": { "7": "optional remark on one line" } }
  ],
  "quiz": [ { "q": "...", "options": ["...", "..."], "answer": 0, "why": "..." } ],
  "try": "optional: a small exercise with a command that works here"
}
```

Segments cover every line in order, with no gap or overlap. In Go code and templates aim for 14 lines or fewer (20 is the maximum); in tests and text, 40. Text fields allow `code`, **bold** and blank lines between paragraphs, and no em dashes. Code files have 2 or 3 quiz questions, other files at most 1.

## How to write

- Read the code first. Say only what is true of it, and never invent a reason.
- Plain, short sentences, addressed to the reader. Define a technical word where it first appears.
- Say what a line is for, not what it says.
- Nothing here has been tested against the real ETA. Never suggest otherwise.
- This is public: no names of people or customers, no private notes, no local paths.

## Fonts

The page embeds Overpass and JetBrains Mono under the SIL Open Font License 1.1. The licence and copyright notices are in `shell/fonts/` and are copied into the page.
