// Asks the session's model whether it takes images, which nothing else
// tells: it sends the model a word, and the same word with a small gray
// image. A model that answers the first and refuses the second takes no
// images, and "refused" is printed. Otherwise nothing is printed: the model
// takes images, or it cannot be asked now.

// How long the model server may take to begin an answer, in ms. The harness
// starts once both requests have an answer or have failed.
const WAIT = 20000;

// 64 by 64 pixels: a model may refuse an image that is smaller than the
// patches that it splits images into.
const PICTURE =
  "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAEAAAABACAAAAACPAi4CAAAAKUlEQVR42u3MQREAAAwCIJtb3RD77SAA6VEEAoFAIBAIBAKBQCAQfA8G18/waiADHKgAAAAASUVORK5CYII=";

// takes reports whether the model server takes a message: it begins an
// answer that is not an error. It throws if the server cannot be reached,
// does not answer in time, or says that it is busy.
async function takes(content) {
  const base = process.env.AVIARY_LLM_BASE_URL.replace(/\/+$/, "");
  const response = await fetch(base + "/chat/completions", {
    method: "POST",
    headers: {
      ...JSON.parse(process.env.AVIARY_LLM_HEADERS || "{}"),
      "Content-Type": "application/json",
      Authorization: "Bearer " + process.env.AVIARY_LLM_API_KEY,
    },
    body: JSON.stringify({
      model: process.env.AVIARY_LLM_MODEL,
      messages: [{ role: "user", content }],
      stream: true,
      max_tokens: 1,
    }),
    signal: AbortSignal.timeout(WAIT),
  });
  if (response.status === 429) throw new Error("the model server is busy");
  // Only the beginning of the answer is read.
  const reader = response.body.getReader();
  const { value } = await reader.read();
  await reader.cancel();
  const begun = new TextDecoder().decode(value);
  return response.ok && !/^data: *\{"error"/m.test(begun);
}

const word = "hi";
const [alone, pictured] = await Promise.allSettled([
  takes(word),
  takes([
    { type: "text", text: word },
    { type: "image_url", image_url: { url: PICTURE } },
  ]),
]);
if (alone.value === true && pictured.value === false) console.log("refused");
