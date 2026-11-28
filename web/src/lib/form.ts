import { isSlug } from "./slug.ts";

// Wrong is a validation error whose message is shown to the user.
export class Wrong extends Error {}

// named reads a form's name and slug, and throws Wrong if the slug is
// invalid.
export function named(data: FormData): { slug: string; name: string } {
  const slug = text(data, "slug");
  if (!slug) throw new Wrong("Enter a slug.");
  if (!isSlug(slug)) {
    throw new Wrong(
      "A slug is 1 to 63 lowercase letters, digits and hyphens. It begins with a letter and does not end with a hyphen.",
    );
  }
  return { slug, name: text(data, "name") };
}

// text returns a form field's trimmed value, or "" if it has none.
export function text(data: FormData, field: string): string {
  const value = data.get(field);
  return typeof value === "string" ? value.trim() : "";
}
