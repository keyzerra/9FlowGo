// Short tasks with one right answer, so that no model has to judge another.
// Change SUITE whenever a task or its check changes: older results then no
// longer count, because they cannot be compared.
export const SUITE = "1";

const NUMBER = "Reply with only the number.";

const bare = (text) => text.replace(/<think>[\s\S]*?<\/think>/g, "").replace(/[*`$]/g, "").trim();
// Some models explain first: what they say last is the answer.
const number = (want) => (text) => {
  const all = bare(text).replace(/(\d),(?=\d{3}\b)/g, "$1").match(/-?\d+(?:\.\d+)?/g);
  return !!all && Math.abs(Number(all[all.length - 1]) - want) < 1e-9;
};
const oneOf = (want, options) => (text) => {
  const words = bare(text).toLowerCase();
  const last = options.map((o) => [words.lastIndexOf(o), o]).sort((a, b) => b[0] - a[0])[0];
  return last[0] >= 0 && last[1] === want;
};

export const AREAS = [
  { id: "math", label: "Math" },
  { id: "logic", label: "Logic" },
  { id: "code", label: "Reading code" },
  { id: "rules", label: "Following rules" },
];

export const TASKS = [
  { id: "math-1", area: "math", title: "Multiply, then subtract", prompt: `What is 47 * 83 - 1296? ${NUMBER}`, check: number(2605) },
  { id: "math-2", area: "math", title: "Discount, then tax", prompt: `A price of 240 is cut by 15%. Then 10% tax is added to the reduced price. What is the final price? ${NUMBER}`, check: number(224.4) },
  { id: "math-3", area: "math", title: "Count the multiples", prompt: `How many integers from 1 to 1000 are divisible by 7 but by neither 2 nor 5? ${NUMBER}`, check: number(57) },
  {
    id: "logic-1", area: "logic", title: "Second oldest",
    prompt: "Anna is older than Budi. Citra is younger than Budi. Dewi is older than Anna. Who is the second oldest? Reply with only the name.",
    check: oneOf("anna", ["anna", "budi", "citra", "dewi"]),
  },
  {
    id: "logic-2", area: "logic", title: "Three wrong labels",
    prompt: "Three boxes are labelled Apples, Oranges and Mixed. One holds only apples, one only oranges, one both, and every label is wrong. You take one fruit from the box labelled Mixed: it is an apple. What does the box labelled Oranges hold? Reply with one word: apples, oranges or mixed.",
    check: oneOf("mixed", ["apples", "oranges", "mixed"]),
  },
  {
    id: "logic-3", area: "logic", title: "Knights and knaves",
    prompt: "Knights always tell the truth and knaves always lie. A says: \"B is a knave.\" B says: \"A and C are of the same kind.\" What is C? Reply with one word: knight or knave.",
    check: oneOf("knave", ["knight", "knave"]),
  },
  {
    id: "code-1", area: "code", title: "Python: a filtered sum",
    prompt: `What does this Python program print? ${NUMBER}\n\nprint(sum(i for i in range(1, 20) if i % 3 == 0 or i % 5 == 0))`,
    check: number(78),
  },
  {
    id: "code-2", area: "code", title: "JavaScript: a chain of arrays",
    prompt: `What does this JavaScript expression evaluate to? ${NUMBER}\n\n[1, 2, 3, 4].map((x) => x * x).filter((x) => x % 2).reduce((a, b) => a + b, 10)`,
    check: number(20),
  },
  {
    id: "code-3", area: "code", title: "Python: a recursion",
    prompt: `What does this Python program print? ${NUMBER}\n\ndef f(n):\n    return n if n < 2 else f(n - 1) + 2 * f(n - 2)\n\nprint(f(7))`,
    check: number(43),
  },
  // The form is the task here, so nothing is forgiven but space around it.
  {
    id: "rules-1", area: "rules", title: "Only JSON",
    prompt: "Return a JSON object with exactly two keys: \"city\", the capital of France, and \"ok\", the boolean true. Output only the JSON, without a code block.",
    check: (text) => {
      try {
        const v = JSON.parse(text.trim());
        return Object.keys(v).length === 2 && v.city === "Paris" && v.ok === true;
      } catch {
        return false;
      }
    },
  },
  {
    id: "rules-2", area: "rules", title: "Eight words with S",
    prompt: "Write one sentence of exactly eight words in which every word starts with the letter S. Output only the sentence.",
    check: (text) => {
      const words = text.trim().split(/\s+/);
      return words.length === 8 && words.every((w) => /^["“]?s/i.test(w));
    },
  },
  {
    id: "rules-3", area: "rules", title: "An exact line",
    prompt: "Write the numbers from 1 to 5 in descending order on one line, separated by \" | \". Output nothing else.",
    check: (text) => text.trim() === "5 | 4 | 3 | 2 | 1",
  },
];

// What the comparison shows of one run.
export function summarize(tasks) {
  const sum = (key) => tasks.reduce((n, t) => n + t[key], 0);
  const timed = tasks.filter((t) => t.ttftMs > 0);
  const share = (list) => (list.length ? Math.round((list.filter((t) => t.passed).length / list.length) * 100) : null);
  const area = Object.fromEntries(AREAS.map((a) => [a.id, share(tasks.filter((t) => t.id.startsWith(`${a.id}-`)))]));
  return {
    ...area,
    right: tasks.filter((t) => t.passed).length,
    total: tasks.length,
    score: share(tasks),
    first: timed.length ? Math.round(sum("ttftMs") / timed.length) : null,
    time: Math.round(sum("ms") / tasks.length) || null,
    speed: sum("ms") ? (sum("tokens") / sum("ms")) * 1000 : null,
    tokens: sum("tokens") || null,
  };
}
