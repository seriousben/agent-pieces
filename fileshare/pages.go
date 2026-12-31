package fileshare

// The two static pages the upload route serves. Each carries its own small
// inline stylesheet and no script, so the page CSP allows only inline styles.

// uploadPage is the single-file upload page. The page CSP allows no script, so
// the form posts natively and the browser renders the response. It is
// deliberately plain: one file input, one button, and the limit line.
const uploadPage = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Upload a file</title>
<style>
body{font:16px/1.5 system-ui,sans-serif;margin:0;padding:2rem;max-width:36rem;margin-inline:auto;color:#1a1a1a}
h1{font-size:1.25rem;margin:0 0 .5rem}
p{color:#555;margin:0 0 1.5rem}
form{display:flex;flex-direction:column;gap:1rem}
input[type=file]{padding:.75rem;border:1px dashed #999;border-radius:6px;background:#fafafa}
button{padding:.7rem 1.2rem;font-size:1rem;border:0;border-radius:6px;background:#1a1a1a;color:#fff;cursor:pointer}
small{color:#777}
</style>
</head>
<body>
<h1>Upload a file</h1>
<p>This file goes to the agent over the tailnet, not through chat. The link works once and expires.</p>
<form method="post" enctype="multipart/form-data">
<input type="file" name="file" required>
<button type="submit">Upload</button>
</form>
<p><small>Limit: {{MAXMB}} MB. Anyone with this link and an allowed tailnet login can upload until it is used.</small></p>
</body>
</html>
`

// uploadResultPage is the post-upload confirmation.
const uploadResultPage = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Uploaded</title>
<style>
body{font:16px/1.5 system-ui,sans-serif;margin:0;padding:2rem;max-width:36rem;margin-inline:auto;color:#1a1a1a}
h1{font-size:1.25rem;margin:0 0 .5rem}
p{color:#555;margin:0}
code{background:#f2f2f2;padding:.1rem .3rem;border-radius:3px}
</style>
</head>
<body>
<h1>Uploaded</h1>
<p>The agent received <code>{{NAME}}</code> and continues in the conversation. You can close this tab.</p>
</body>
</html>
`
