import { NextResponse, type NextRequest } from "next/server";

const SESSION_COOKIE = "cc_session";
const WIDGET_PAGE = /^\/widget\/(wk_[A-Za-z0-9_-]{22})$/;
const PROTECTED = ["/platform", "/admin", "/agent", "/live", "/calls", "/callbacks"];

/**
 * 1. Signed-in areas: requests without a session cookie are redirected to the login page before
 *    rendering. The real check (session validity and role) happens on the server in each page via
 *    requireRole, and again in the Go API.
 * 2. Widget iframe: only the tenant's allowed websites may embed it. Browsers enforce this through
 *    the CSP frame-ancestors directive, which must be sent as a response header.
 * 3. Every other page gets security headers: nobody may frame it (clickjacking), and a strict
 *    nonce-based Content-Security-Policy is sent in report-only mode until it has been checked on staging.
 */
export async function proxy(request: NextRequest) {
  const { pathname } = request.nextUrl;
  if (pathname.startsWith("/widget/")) return widgetFrameAncestors(request, pathname);

  if (PROTECTED.some((p) => pathname === p || pathname.startsWith(`${p}/`)) && !request.cookies.has(SESSION_COOKIE)) {
    const login = new URL("/login", request.url);
    login.searchParams.set("next", pathname + request.nextUrl.search);
    return NextResponse.redirect(login);
  }
  return withSecurityHeaders(request);
}

/** Origin (scheme://host[:port]) of a URL setting, or null when unset or malformed. */
function origin(value: string | undefined): string | null {
  try {
    return value ? new URL(value).origin : null;
  } catch {
    return null;
  }
}

function withSecurityHeaders(request: NextRequest) {
  const nonce = btoa(crypto.randomUUID());
  const dev = process.env.NODE_ENV !== "production";
  // Browsers connect to the media server (wss) and play recordings straight from storage.
  const livekit = process.env.LIVEKIT_PUBLIC_URL ?? "";
  const media = [origin(process.env.STORAGE_PUBLIC_URL)].filter((o): o is string => o !== null);
  const connect = ["'self'", ...(livekit ? [livekit.replace(/\/+$/, "")] : []), ...media, ...(dev ? ["ws:", "http:"] : [])];

  const report = [
    "default-src 'self'",
    `script-src 'self' 'nonce-${nonce}' 'strict-dynamic'${dev ? " 'unsafe-eval'" : ""}`,
    "style-src 'self' 'unsafe-inline'",
    "img-src 'self' data: blob:",
    "font-src 'self' data:",
    `connect-src ${connect.join(" ")}`,
    `media-src 'self' blob: ${media.join(" ")}`.trim(),
    "object-src 'none'",
    "base-uri 'self'",
    "form-action 'self'",
    "frame-ancestors 'none'",
    "report-uri /api/csp-report",
  ].join("; ");

  const requestHeaders = new Headers(request.headers);
  requestHeaders.set("x-nonce", nonce);
  // Next.js reads the nonce from the request's CSP header and applies it to its own scripts.
  requestHeaders.set("Content-Security-Policy-Report-Only", report);
  const response = NextResponse.next({ request: { headers: requestHeaders } });

  // Enforced now: nobody may frame the app. The strict policy above only reports until staging confirms it.
  response.headers.set("Content-Security-Policy", "frame-ancestors 'none'");
  response.headers.set("Content-Security-Policy-Report-Only", report);
  response.headers.set("X-Content-Type-Options", "nosniff");
  response.headers.set("Referrer-Policy", "strict-origin-when-cross-origin");
  response.headers.set("Permissions-Policy", "camera=(), microphone=(self), geolocation=(), payment=()");
  if (!dev) response.headers.set("Strict-Transport-Security", "max-age=31536000; includeSubDomains");
  return response;
}

async function widgetFrameAncestors(request: NextRequest, pathname: string) {
  const match = WIDGET_PAGE.exec(pathname);
  if (!match) return NextResponse.next(); // e.g. /widget/<key>/config, which is meant to be fetched cross-origin

  let ancestors = "'none'";
  try {
    const res = await fetch(new URL(`/v1/public/widgets/${match[1]}`, process.env.API_BASE_URL), { cache: "no-store" });
    if (res.ok) {
      const cfg: { frame_ancestors?: string[] } = await res.json();
      // Origins were validated by the API (scheme://host[:port] only), so they are safe to emit.
      if (cfg.frame_ancestors?.length) ancestors = cfg.frame_ancestors.join(" ");
    }
  } catch {
    // API unreachable: fail closed (no embedding allowed). The page itself will show an error.
  }
  const response = NextResponse.next();
  response.headers.set("Content-Security-Policy", `frame-ancestors ${ancestors}`);
  response.headers.set("X-Content-Type-Options", "nosniff");
  return response;
}

export const config = {
  // Everything except API routes (event streams), Next internals and static files.
  matcher: ["/((?!api/|_next/static|_next/image|.*\\..*).*)"],
};
