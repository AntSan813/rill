// Request references are server-generated identifiers, never copied from URLs
// or request headers. Older servers/fixtures can omit them.
export function requestReference(response: Response): string | undefined {
  const value = response.headers.get("X-Request-ID") || "";
  return /^[A-Za-z0-9_-]{16,64}$/.test(value) ? value : undefined;
}

export function referencedError(message: string, response: Response, include = response.status >= 500): string {
  const reference = include ? requestReference(response) : undefined;
  return reference ? `${message} Reference: ${reference}.` : message;
}
