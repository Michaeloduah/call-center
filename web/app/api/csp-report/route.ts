const MAX_REPORT_BYTES = 8 * 1024;

/**
 * Receives Content-Security-Policy violation reports (the policy is report-only until it has been
 * reviewed on staging). Reports are logged, never stored or echoed; oversized bodies are dropped.
 */
export async function POST(request: Request) {
  const text = await request.text();
  if (text.length <= MAX_REPORT_BYTES) {
    console.warn("csp-report", text.replace(/[\r\n]+/g, " "));
  }
  return new Response(null, { status: 204 });
}
