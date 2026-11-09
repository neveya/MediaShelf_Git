# MediaShelf 외부 네트워크 접속

MediaShelf는 현재 HTTP 서버이며 자체 인증서 발급이나 인터넷 연결 중계는 하지 않습니다. 개인용으로는 **Tailscale 사설 연결**을 먼저 권합니다. 아래는 설정 방법 안내이며, 이 작업에서 외부 공개·공유기·방화벽 설정을 변경하지 않았습니다.

## 방법 1: 내 기기끼리 Tailscale로 연결 — 추천

1. 서버 Windows PC와 접속할 Android/iOS/다른 PC에 [Tailscale](https://tailscale.com/download)을 설치합니다.
2. 같은 개인 계정으로 로그인하고 각 기기의 연결을 켭니다.
3. 서버 PC의 Tailscale 주소를 확인합니다. 일반적으로 `100.x.y.z` 형태입니다. 기존 `192.168.*` 주소와 다릅니다.
4. MediaShelf를 실행한 상태에서 휴대폰 Wi-Fi를 끄고 LTE/5G로 전환합니다. 휴대폰의 Tailscale 연결은 켜 둡니다.
5. 브라우저에서 `http://서버의Tailscale주소:8787`을 열고 MediaShelf 비밀번호로 로그인합니다.

예시 형식은 `http://100.80.90.100:8787`입니다. 이 숫자는 예시이므로 반드시 자신의 서버 주소로 바꿉니다. 기기가 네트워크를 옮겨도 Tailscale 주소를 사용합니다. 설치와 기기 연결은 [Tailscale 공식 시작 안내](https://tailscale.com/docs/how-to/quickstart)를 참고하세요.

CX 파일 탐색기는 WebDAV 호스트를 서버의 Tailscale 주소로 바꾸고, 포트 `8787`, 경로 `/dav/`, 관리자 승인 후 브라우저의 `다른 기기에서 접속` 탭에서 발급한 기기별 WebDAV 사용자 이름과 비밀번호를 사용합니다. 기존 공용 `media` 계정은 사용할 수 없습니다. 별도 포트포워딩을 먼저 만들 필요는 없습니다. 접속이 차단되면 Windows 방화벽과 Tailscale 접근 정책에서 해당 연결이 허용되어 있는지 확인합니다.

이 방법에서는 서버 프로그램 자체는 계속 단일 EXE입니다. 외부 연결을 위해 각 기기에 Tailscale 앱을 추가로 설치하는 것입니다. 휴대폰에서 다른 VPN을 동시에 쓰고 있다면 운영체제의 VPN 동시 사용 제한을 확인하세요.

관리 화면 `8788`은 계속 서버 PC 전용으로 둡니다. Tailscale로 감상 서버 `8787`에 연결해도 관리 기능을 외부에 공개하지 않습니다.

### 선택: Tailscale 내부에서도 HTTPS 주소 사용

Tailscale 설치 후 Windows 터미널에서 다음 명령을 사용할 수 있습니다.

```powershell
tailscale serve --bg http://127.0.0.1:8787
tailscale serve status
```

Tailscale이 안내하는 HTTPS 활성화 절차를 완료하고, 출력된 HTTPS 주소로 접속합니다. Serve는 Tailscale 네트워크 내부용입니다. 일반 인터넷 전체에 공개하는 Funnel과 다릅니다. 기존 Serve 설정이 있다면 먼저 `tailscale serve status`로 확인하세요. [공식 Serve 문서](https://tailscale.com/docs/reference/tailscale-cli/serve)

이 Serve 경로와 실제 CX 앱 조합은 이번 개발 환경에서 연결 테스트하지 않았습니다. MediaShelf의 브라우저용 HTTP·WebDAV 기능은 별도로 테스트했습니다.

## 방법 2: 접속 기기에 앱 없이 브라우저 URL만 사용

이 경우 서버를 HTTPS 웹 서비스로 공개하는 별도 구성이 필요합니다. 예를 들면 다음과 같습니다.

```text
외부 브라우저 → https://media.example.com
              → 공유기 → HTTPS 중계 서버(Caddy)
                       → 127.0.0.1:8787 MediaShelf
```

기본 준비 사항:

- 사용할 도메인과 서버 회선의 외부 접속 가능한 공인 IP
- 도메인의 DNS를 해당 공인 IP에 연결; IP가 바뀌는 회선이면 갱신 수단
- 서버 PC의 내부 IP를 고정하거나 DHCP 예약
- HTTPS 중계 서버 설치 및 인증서 관리
- 공유기에서 필요한 외부 TCP 80/443을 중계 서버로 전달; 8787/8788은 직접 공개하지 않음

Caddy 설정 파일의 예시는 다음과 같습니다. 도메인은 본인 소유 주소로 바꿉니다.

```caddyfile
media.example.com {
    reverse_proxy 127.0.0.1:8787
}
```

Caddy는 조건이 갖춰지면 인증서를 자동 발급·갱신할 수 있습니다. [공식 HTTPS 시작 안내](https://caddyserver.com/docs/quick-starts/https), [공식 역방향 프록시 안내](https://caddyserver.com/docs/quick-starts/reverse-proxy)

공유기 뒤에 통신사 NAT가 있거나 외부 인바운드 연결이 차단된 회선이면 포트포워딩만으로는 연결되지 않을 수 있습니다. 이 경우 회선 조건 변경이나 터널 연결이 추가로 필요합니다. 현재 공유기·회선 상태는 확인하지 않았습니다.

이 방식은 접속 기기에는 앱이 필요 없지만 서버 쪽에는 HTTPS 중계 프로그램이 추가됩니다. HTTPS만 추가한다고 전체 보안 검토가 끝나는 것은 아니므로, 지금의 개인용 MediaShelf에는 사설 연결을 우선 권합니다. **현재 HTTP 8787을 그대로 공인 인터넷에 포트포워딩하는 방법은 사용하지 마세요.**

## 공통 사항

- 서버 PC와 MediaShelf가 켜져 있어야 합니다. 화면 꺼짐은 괜찮지만 시스템 절전은 접속을 중단합니다.
- 외부 동영상 재생 속도는 집 인터넷 업로드 속도와 연결 경로에 좌우됩니다.
- 전체 화면 버튼 지원 여부와 영상 코덱 지원은 사용하는 브라우저에 따릅니다.
- 접속 계정·즐겨찾기·공유 폴더는 기존 MediaShelf 설정을 그대로 사용합니다.
