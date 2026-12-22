package vhost

import (
	"bytes"
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"havenamp/internal/core"
)

//go:embed adminer.css
var adminerThemeCSS []byte

const (
	// DefaultAdminerDomain adalah domain lokal standar untuk mengakses Adminer di HavenAMP.
	DefaultAdminerDomain = "db.test"

	adminerLauncherMarker       = "// HAVENAMP_ADMINER_LAUNCHER"
	legacyAdminerLauncherMarker = "// LIPL_ADMINER_LAUNCHER"
)

// adminerLauncherPHP membungkus adminer.php agar login root lokal tanpa password
// diizinkan khusus dari 127.0.0.1 / ::1 tanpa header proxy/tunnel, mendukung Adminer 4.x maupun 5.x/6.x (namespaced),
// serta menyisipkan inisialisasi tema anti-FOUC dan kontrol tema Cerah/Gelap/Sistem pada respons HTML.
const adminerLauncherPHP = `<?php
// HAVENAMP_ADMINER_LAUNCHER
$remoteAddr = $_SERVER['REMOTE_ADDR'] ?? '';
if ($remoteAddr !== '127.0.0.1' && $remoteAddr !== '::1') {
    http_response_code(403);
    exit('Akses Adminer lokal hanya diizinkan dari 127.0.0.1.');
}
// Tunnel/proxy (cloudflared, ngrok) terhubung dari 127.0.0.1, jadi tolak request yang membawa header proxy.
foreach (['HTTP_CF_CONNECTING_IP', 'HTTP_CF_RAY', 'HTTP_X_FORWARDED_FOR', 'HTTP_X_REAL_IP', 'HTTP_FORWARDED', 'HTTP_CDN_LOOP'] as $proxyHeader) {
    if (isset($_SERVER[$proxyHeader])) {
        http_response_code(403);
        exit('Akses Adminer melalui proxy atau tunnel tidak diizinkan.');
    }
}

function adminer_object() {
    if (class_exists('\Adminer\Adminer')) {
        return new class extends \Adminer\Adminer {
            public function login($login, $password): bool {
                return true;
            }
        };
    }
    if (class_exists('\Adminer')) {
        return new class extends \Adminer {
            public function login($login, $password): bool {
                return true;
            }
        };
    }
    return null;
}

if (PHP_SAPI !== 'cli' && !isset($_GET['file']) && !isset($_POST['export'])) {
    ob_start(static function (string $html): string {
        foreach (headers_list() as $header) {
            if (stripos($header, 'Content-Type:') === 0 && stripos($header, 'text/html') === false) {
                return $html;
            }
        }
        if (stripos($html, '<head') === false || stripos($html, '</body>') === false) {
            return $html;
        }

        $headInject = '<meta name="color-scheme" content="light dark">'
            . '<script>(function(){var k="havenamp_adminer_theme",p="system";try{var s=localStorage.getItem(k);if(s==="dark"||s==="light"||s==="system")p=s;}catch(e){}var m=window.matchMedia&&window.matchMedia("(prefers-color-scheme: dark)").matches;var t=p==="system"?(m?"dark":"light"):p;var r=document.documentElement;r.setAttribute("data-theme",t);r.setAttribute("data-theme-pref",p);var meta=document.querySelector("meta[name=color-scheme]");if(meta)meta.content=p==="system"?"light dark":t;})();</script>';

        $bodyInject = '<div id="havenamp-theme-switch" role="group" aria-label="Pilih tema Adminer">'
            . '<button type="button" data-theme-pref="light" aria-pressed="false">Cerah</button>'
            . '<button type="button" data-theme-pref="dark" aria-pressed="false">Gelap</button>'
            . '<button type="button" data-theme-pref="system" aria-pressed="false">Sistem</button>'
            . '</div>'
            . '<script>(function(){var k="havenamp_adminer_theme",mq=window.matchMedia?window.matchMedia("(prefers-color-scheme: dark)"):null,sw=document.getElementById("havenamp-theme-switch");'
            . 'function readPref(){try{var s=localStorage.getItem(k);if(s==="dark"||s==="light"||s==="system")return s;}catch(e){}return "system";}'
            . 'function apply(p,save){var dark=mq?mq.matches:false;var t=p==="system"?(dark?"dark":"light"):p;var r=document.documentElement;r.setAttribute("data-theme",t);r.setAttribute("data-theme-pref",p);var meta=document.querySelector("meta[name=color-scheme]");if(meta)meta.content=p==="system"?"light dark":t;if(save){try{if(p==="system")localStorage.removeItem(k);else localStorage.setItem(k,p);}catch(e){}}if(sw){var btns=sw.querySelectorAll("button[data-theme-pref]");for(var i=0;i<btns.length;i++){var on=btns[i].getAttribute("data-theme-pref")===p;btns[i].classList.toggle("active",on);btns[i].setAttribute("aria-pressed",on?"true":"false");}}}'
            . 'if(sw){sw.addEventListener("click",function(ev){var b=ev.target&&ev.target.closest?ev.target.closest("button[data-theme-pref]"):null;if(b)apply(b.getAttribute("data-theme-pref")||"system",true);});}'
            . 'apply(readPref(),false);'
            . 'if(mq){var onMq=function(){if(readPref()==="system")apply("system",false);};if(mq.addEventListener)mq.addEventListener("change",onMq);else if(mq.addListener)mq.addListener(onMq);}'
            . 'window.addEventListener("storage",function(ev){if(ev.key===k)apply(readPref(),false);});'
            . 'var tblList=document.getElementById("tables");if(tblList&&!document.getElementById("havenamp-table-filter")){var wrap=document.createElement("div");wrap.className="havenamp-table-filter";var inp=document.createElement("input");inp.type="search";inp.id="havenamp-table-filter";inp.placeholder="Filter tabel...";inp.setAttribute("aria-label","Filter daftar tabel");inp.autocomplete="off";wrap.appendChild(inp);tblList.parentNode.insertBefore(wrap,tblList);inp.addEventListener("input",function(){var q=inp.value.trim().toLowerCase();var items=tblList.querySelectorAll("li");for(var i=0;i<items.length;i++){items[i].style.display=!q||items[i].textContent.toLowerCase().indexOf(q)!==-1?"":"none";}});}'
            . 'var content=document.getElementById("content");if(content){var boxes=content.querySelectorAll(".scrollable");for(var j=0;j<boxes.length;j++){if(!boxes[j].hasAttribute("tabindex"))boxes[j].setAttribute("tabindex","0");if(!boxes[j].hasAttribute("role"))boxes[j].setAttribute("role","region");if(!boxes[j].hasAttribute("aria-label"))boxes[j].setAttribute("aria-label","Tabel data");}var tables=content.querySelectorAll("table:not(.layout)");for(var n=0;n<tables.length;n++){var tbl=tables[n];if(!tbl.closest(".scrollable")){var box=document.createElement("div");box.className="scrollable havenamp-table-wrap";box.setAttribute("tabindex","0");box.setAttribute("role","region");box.setAttribute("aria-label","Tabel data");tbl.parentNode.insertBefore(box,tbl);box.appendChild(tbl);}}}'
            . '})();</script>';

        $updated = preg_replace('/<head\b[^>]*>/i', '$0' . $headInject, $html, 1);
        if (!is_string($updated)) {
            $updated = $html;
        }
        $pos = strripos($updated, '</body>');
        if ($pos !== false) {
            $updated = substr($updated, 0, $pos) . $bodyInject . substr($updated, $pos);
        }
        return $updated;
    });
}

require __DIR__ . '/adminer.php';
`

// HasAdminerBinary memeriksa apakah file adminer.php tersedia di direktori adminerDir.
func HasAdminerBinary(adminerDir string) bool {
	if strings.TrimSpace(adminerDir) == "" {
		return false
	}
	return core.FileExists(filepath.Join(adminerDir, "adminer.php"))
}

func ensureAdminerCSS(adminerDir string) error {
	cssPath := filepath.Join(adminerDir, "adminer.css")
	if existing, err := os.ReadFile(cssPath); err == nil && bytes.Equal(existing, adminerThemeCSS) {
		return nil
	}
	if err := writeFileAtomic(cssPath, adminerThemeCSS); err != nil {
		return fmt.Errorf("gagal membuat tema Adminer %s: %w", cssPath, err)
	}
	return nil
}

// EnsureAdminerAssets selalu menyinkronkan adminer.css dan index.php peluncur bawaan HavenAMP
// di sebelah adminer.php tanpa menimpa adminer.php asli ataupun index.php kustom pengguna.
func EnsureAdminerAssets(adminerDir string) (bool, error) {
	if !HasAdminerBinary(adminerDir) {
		return false, nil
	}

	if err := ensureAdminerCSS(adminerDir); err != nil {
		return false, err
	}

	indexPath := filepath.Join(adminerDir, "index.php")
	if existing, err := os.ReadFile(indexPath); err == nil {
		content := string(existing)
		if !strings.Contains(content, adminerLauncherMarker) && !strings.Contains(content, legacyAdminerLauncherMarker) {
			// Hormati file index.php buatan pengguna sendiri.
			return true, nil
		}
		if content == adminerLauncherPHP {
			return true, nil
		}
	}

	if err := writeFileAtomic(indexPath, []byte(adminerLauncherPHP)); err != nil {
		return false, fmt.Errorf("gagal membuat peluncur Adminer %s: %w", indexPath, err)
	}
	return true, nil
}

// EnsureAdminerLauncher merupakan alias kompatibel untuk EnsureAdminerAssets.
func EnsureAdminerLauncher(adminerDir string) (bool, error) {
	return EnsureAdminerAssets(adminerDir)
}
