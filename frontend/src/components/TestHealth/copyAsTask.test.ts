import { expect, test } from "vitest";
import { copyAsTask, type HealthFingerprint } from "./copyAsTask";

const FINGERPRINT: HealthFingerprint = {
  id: "fp-1",
  kind: "exception",
  exceptionType: "java.lang.NullPointerException",
  message: 'Cannot invoke "Foo.bar()" because "foo" is null',
  topFrame: "com.example.Foo.run(Foo.java:42)",
  bad: true,
  // Contains a run of three backticks, so it needs a longer fence.
  excerpt: [
    "java.lang.NullPointerException: Cannot invoke ...",
    "  at com.example.Foo.run(Foo.java:42)",
    "```",
    "  at com.example.FooTest.test(FooTest.java:7)",
  ].join("\n"),
  targets: 1,
  runsWith: 30,
  occurrences: 120,
  retryLines: 0,
  firstSeen: "2026-11-14T00:00:00Z",
  lastSeen: "2026-11-27T00:00:00Z",
  exampleInvocationID: "00000000-0000-4000-8000-000000000001",
  exampleLabels: ["//app/foo:foo_test"],
};

test("formats a test-specific fingerprint as a Markdown task", () => {
  const md = copyAsTask({
    label: "//app/foo:foo_test",
    fingerprint: FINGERPRINT,
    runsWith: 12,
    occurrences: 48,
    source: "main",
    windowDays: 14,
    portalUrl: "https://portal.example.com",
  });
  expect(md).toMatchInlineSnapshot(`
    "# Fix \`java.lang.NullPointerException\` in \`//app/foo:foo_test\`

    ## What

    - Kind: exception
    - Type: \`java.lang.NullPointerException\` (usually a programming bug)
    - Message: \`Cannot invoke "Foo.bar()" because "foo" is null\`
    - Top frame: \`com.example.Foo.run(Foo.java:42)\`

    ## Where

    - \`//app/foo:foo_test\`

    ## How often

    In the last 14 days of the \`main\` build source:

    - Runs whose log contains it: 12
    - Occurrences: 48
    - First seen: 2026-11-14
    - Last seen: 2026-11-27

    ## Excerpt

    \`\`\`\`text
    java.lang.NullPointerException: Cannot invoke ...
      at com.example.Foo.run(Foo.java:42)
    \`\`\`
      at com.example.FooTest.test(FooTest.java:7)
    \`\`\`\`

    ## Example

    - Invocation: https://portal.example.com/bazel-invocations/00000000-0000-4000-8000-000000000001
    - Test health: https://portal.example.com/tests/health/target?label=%2F%2Fapp%2Ffoo%3Afoo_test&source=main&windowDays=14

    ## Done when

    The fingerprint no longer appears in this test's logs.
    "
  `);
});

test("formats a shared fingerprint with the labels it was seen in", () => {
  const md = copyAsTask({
    fingerprint: {
      ...FINGERPRINT,
      kind: "error",
      exceptionType: null,
      message: "Failed to get host name",
      topFrame: null,
      bad: false,
      excerpt: "ERROR Failed to get host name",
      targets: 42,
      exampleInvocationID: null,
      exampleLabels: ["//app/foo:foo_test", "//app/bar:bar_test"],
    },
    runsWith: 300,
    source: "main",
    windowDays: 7,
    portalUrl: "https://portal.example.com",
  });
  expect(md).toContain("# Fix shared problem: `Failed to get host name`\n");
  expect(md).toContain("- Kind: error\n");
  expect(md).not.toContain("- Type:");
  expect(md).not.toContain("- Top frame:");
  expect(md).toContain(
    "Seen in 42 tests, for example:\n\n- `//app/foo:foo_test`\n- `//app/bar:bar_test`",
  );
  expect(md).toContain("- Runs whose log contains it: 300");
  // Without an occurrence count, the fingerprint's own total is used.
  expect(md).toContain("- Occurrences: 120");
  expect(md).toContain("```text\nERROR Failed to get host name\n```");
  expect(md).toContain("No example invocation is available.");
  expect(md).toContain("The fingerprint no longer appears in this test's logs");
});

test("keeps inline code intact when the message contains backticks", () => {
  const md = copyAsTask({
    label: "//app/foo:foo_test",
    fingerprint: { ...FINGERPRINT, message: "bad `value`\nsecond line" },
    runsWith: 1,
    source: "main",
    windowDays: 14,
    portalUrl: "https://portal.example.com",
  });
  expect(md).toContain("- Message: `` bad `value` second line ``");
});

const INJECTIONS = [
  ["HTML", "<b>x</b>"],
  ["a link", "[x](http://y)"],
  ["a mention", "@someone"],
];

for (const [name, text] of INJECTIONS) {
  test(`keeps ${name} in the message out of the title's Markdown`, () => {
    const md = copyAsTask({
      label: "//app/foo:foo_test",
      fingerprint: { ...FINGERPRINT, exceptionType: null, message: text },
      runsWith: 1,
      source: "main",
      windowDays: 14,
      portalUrl: "https://portal.example.com",
    });
    expect(md.split("\n")[0]).toBe(
      `# Fix \`${text}\` in \`//app/foo:foo_test\``,
    );
  });
}

test("keeps a label with Markdown characters inside inline code", () => {
  const md = copyAsTask({
    label: "//app/foo:[x](y)_<b>@x",
    fingerprint: FINGERPRINT,
    runsWith: 1,
    source: "main",
    windowDays: 14,
    portalUrl: "https://portal.example.com",
  });
  expect(md.split("\n")[0]).toBe(
    "# Fix `java.lang.NullPointerException` in `//app/foo:[x](y)_<b>@x`",
  );
});

test("uses a longer backtick run in the title when the message has backticks", () => {
  const md = copyAsTask({
    fingerprint: {
      ...FINGERPRINT,
      exceptionType: null,
      message: "bad `value` and ``more``",
    },
    runsWith: 1,
    source: "main",
    windowDays: 14,
    portalUrl: "https://portal.example.com",
  });
  expect(md.split("\n")[0]).toBe(
    "# Fix shared problem: ``` bad `value` and ``more`` ```",
  );
});

test("leaves out an empty source", () => {
  const md = copyAsTask({
    label: "//app/foo:foo_test",
    fingerprint: FINGERPRINT,
    runsWith: 1,
    source: "",
    windowDays: 14,
    portalUrl: "https://portal.example.com",
  });
  expect(md).toContain("In the last 14 days:\n");
  expect(md).not.toContain("build source");
  expect(md).toContain(
    "/tests/health/target?label=%2F%2Fapp%2Ffoo%3Afoo_test&windowDays=14\n",
  );
});

test("falls back to the kind when the message and type are empty", () => {
  const empty = { ...FINGERPRINT, exceptionType: null, message: "" };
  const specific = copyAsTask({
    label: "//app/foo:foo_test",
    fingerprint: { ...empty, kind: "error" },
    runsWith: 1,
    source: "main",
    windowDays: 14,
    portalUrl: "https://portal.example.com",
  });
  expect(specific.split("\n")[0]).toBe(
    "# Fix an error without a message in `//app/foo:foo_test`",
  );
  expect(specific).toContain("- Message: (empty)\n");
  // No empty code span outside the excerpt's fence.
  expect(specific.split("## Excerpt")[0]).not.toContain("``");

  const shared = copyAsTask({
    fingerprint: { ...empty, kind: "crash", topFrame: null },
    runsWith: 1,
    source: "main",
    windowDays: 14,
    portalUrl: "https://portal.example.com",
  });
  expect(shared.split("\n")[0]).toBe(
    "# Fix shared problem: a crash without a message",
  );
});
