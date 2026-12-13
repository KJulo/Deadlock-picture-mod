# Etapa 15: la API gratis en Oracle Cloud (Always Free)

**Archivos:** `backend/deploy/oracle/` (`setup-vm.sh`, `compose.yaml`, `Caddyfile`, `deploy.sh`) y los targets `make oracle-setup` / `make deploy-oracle`.

## Por qué Oracle y no Cloud Run
Cloud Run cobra por uso y no tiene un tope de gasto: un ataque puede generar una factura. Una cuenta de Oracle **que nunca se pasa a "Pay As You Go"** solo puede usar recursos Always Free. En el peor caso, la API se cae o se pone lenta, pero no llega ninguna factura. La contra es que la VM la administras tú.

## Cómo queda
```
navegador ──HTTPS──> Caddy (:443, certificado Let's Encrypt automático) ──> api:8080 (solo red interna)
```
- La imagen se **construye en la VM** y no se sube a ningún registro. Los archivos de Valve (`templates/`) solo viven en tu PC y en tu VM.
- El contenedor de la API corre con el sistema de archivos de solo lectura, sin capabilities, con 2 GB de RAM como máximo y sin puertos abiertos al host.
- Caddy deja la IP real del cliente en `X-Forwarded-For`, que es el dato que usa el rate limit por IP de la API.

## Pasos que haces tú (una vez)
1. **Cuenta:** crea la cuenta en https://signup.cloud.oracle.com. La **región de origen no se puede cambiar después**. Elige una con capacidad A1 (Santiago o una de EE.UU.). **No hagas el upgrade a Pay As You Go.**
2. **VM:** Compute → Instances → Create.
   - Imagen: **Canonical Ubuntu 24.04**.
   - Shape: **VM.Standard.A1.Flex**, con 2 OCPU y 12 GB (lo que hoy permite Always Free; revisa la etiqueta "Always Free-eligible").
   - SSH: sube tu llave pública (`~/.ssh/id_ed25519.pub`).
   - Anota la IP pública.
   - Si dice "out of capacity", reintenta más tarde o prueba otro availability domain.
3. **Puertos en la red de Oracle:** Networking → VCN → la subnet → Security List → Add Ingress Rules, con origen `0.0.0.0/0`: TCP 80, TCP 443 y UDP 443. Este es el firewall de Oracle. El de la VM lo abre `setup-vm.sh`.
4. **Nombre para la API:** HTTPS necesita un nombre de dominio. Gratis: en https://www.duckdns.org crea, por ejemplo, `catmod-api.duckdns.org` y apúntalo a la IP. Con dominio propio, un registro `A` hacia la IP.

## Pasos con make
```bash
make fetch                                             # templates/ desde tu Deadlock (si no lo tienes)
ORACLE_HOST=ubuntu@IP make oracle-setup                # firewall, Docker, rotación de logs y updates automáticos
ORACLE_HOST=ubuntu@IP API_DOMAIN=catmod-api.duckdns.org \
  ALLOWED_ORIGINS=https://catmod.pages.dev make deploy-oracle
```
El primer deploy tarda varios minutos, porque compila Go y el C del BC7 en la VM. Termina probando `https://API_DOMAIN/healthz`. Para actualizar, repite `make deploy-oracle`.

Después, en Cloudflare Pages usa `PUBLIC_API_BASE=https://catmod-api.duckdns.org`.

## Operación
- Logs: `ssh ubuntu@IP 'cd catmod && docker compose logs -f --tail 100'`
- Versión desplegada: `ssh ubuntu@IP 'grep CATMOD_VERSION catmod/.env'`
- Si la VM se reinicia, los contenedores vuelven solos (`restart: unless-stopped`).

## Riesgos que conviene conocer
- **Oracle reclama VMs Always Free "inactivas"** (uso bajo durante 7 días). Hay reportes de VMs apagadas aunque se estaban usando. Si te pasa, se vuelve a encender desde la consola, y `make deploy-oracle` deja todo como estaba.
- **Si más adelante pasas la API por el proxy de Cloudflare**, el rate limit vería las IPs de Cloudflare y no las de los clientes. Antes de activarlo hay que ajustar el `Caddyfile` (`CF-Connecting-IP`) y dejar entrar solo los rangos de Cloudflare.
