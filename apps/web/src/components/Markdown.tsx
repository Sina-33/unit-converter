import ReactMarkdown from "react-markdown";
import remarkGfm from "remark-gfm";

/**
 * Report rendering.
 *
 * Report bodies are model-authored text derived from documents a tenant
 * uploaded, so they are untrusted twice over. react-markdown builds a React
 * element tree directly and never touches `innerHTML`; raw HTML in the source
 * is not enabled (no `rehype-raw`), so a `<script>` or an `onerror` attribute
 * inside a document is rendered as literal text rather than parsed.
 *
 * Links get `rel="noopener noreferrer"` and open in a new tab, and any scheme
 * other than http(s) or mailto is rendered as plain text — `javascript:` in a
 * citation must not become a clickable anchor.
 */

const SAFE_SCHEMES = /^(https?:|mailto:|#|\/)/i;

export function Markdown({ children }: { children: string }) {
  return (
    <div className="prose">
      <ReactMarkdown
        remarkPlugins={[remarkGfm]}
        components={{
          a({ href, children: label, ...props }) {
            if (!href || !SAFE_SCHEMES.test(href)) {
              return <span {...props}>{label}</span>;
            }
            return (
              <a href={href} target="_blank" rel="noopener noreferrer" {...props}>
                {label}
              </a>
            );
          },
          table({ children: content }) {
            // Wide comparison tables are common in these reports; without the
            // scroll container they push the whole page sideways.
            return (
              <div className="table-wrap">
                <table>{content}</table>
              </div>
            );
          },
          img() {
            // Reports are text deliverables. An image reference would be a
            // remote fetch triggered by model output, which is a tracking
            // vector with no upside here.
            return null;
          },
        }}
      >
        {children}
      </ReactMarkdown>
    </div>
  );
}
