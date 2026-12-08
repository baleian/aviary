//! The HTTP proxy through which the commands that people run reach out. A
//! command's network has only loopback, where the runner listens at ADDRESS,
//! which the command's environment names as the proxy of HTTP and HTTPS. The
//! runner connects for the command from the sandbox's network, where
//! Substrate's egress gateway applies the sandbox's policy, but not to the
//! sandbox itself, so that the command does not reach the runner or the
//! harness. It takes CONNECT, and plain requests for an absolute http URL.

use std::convert::Infallible;
use std::io;
use std::net::{IpAddr, Ipv4Addr, SocketAddr, SocketAddrV4, UdpSocket};
use std::time::Duration;

use http_body_util::combinators::BoxBody;
use http_body_util::{BodyExt, Empty, Full};
use hyper::body::{Bytes, Incoming};
use hyper::header::{HOST, HeaderValue, PROXY_AUTHORIZATION};
use hyper::http::uri::PathAndQuery;
use hyper::service::service_fn;
use hyper::{Method, Request, Response, StatusCode, Uri};
use hyper_util::rt::TokioIo;
use tokio::net::{TcpListener, TcpStream};
use tokio_util::sync::CancellationToken;

/// Where the runner listens in a command's network.
pub(crate) const ADDRESS: SocketAddrV4 = SocketAddrV4::new(Ipv4Addr::LOCALHOST, 3128);

/// Returns the variables that make a command's tools use the proxy, but for
/// the command's own network.
pub(crate) fn environment() -> Vec<(String, String)> {
    let proxy = format!("http://{ADDRESS}");
    let mut variables: Vec<(String, String)> =
        ["HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy"]
            .map(|name| (name.to_owned(), proxy.clone()))
            .into();
    for name in ["NO_PROXY", "no_proxy"] {
        variables.push((name.to_owned(), "localhost,127.0.0.1,::1".to_owned()));
    }
    // Node.js uses the proxy only when asked to.
    variables.push(("NODE_USE_ENV_PROXY".to_owned(), "1".to_owned()));
    variables
}

type Body = BoxBody<Bytes, hyper::Error>;

/// Why the proxy does not pass a request on, as its answer to the command.
struct Refused {
    status: StatusCode,
    why: String,
}

impl Refused {
    fn new(status: StatusCode, why: String) -> Self {
        Self { status, why }
    }

    fn answer(self) -> Response<Body> {
        let mut answer = Response::new(
            Full::new(Bytes::from(self.why + "\n"))
                .map_err(|never| match never {})
                .boxed(),
        );
        *answer.status_mut() = self.status;
        answer
    }
}

/// The proxy of a command, which stops when it is dropped, with the
/// connections that it passes.
pub(crate) struct Proxy {
    stop: CancellationToken,
}

impl Drop for Proxy {
    fn drop(&mut self) {
        self.stop.cancel();
    }
}

impl Proxy {
    /// Serves the commands that connect to the listener.
    pub(crate) fn serve(listener: std::net::TcpListener) -> io::Result<Self> {
        Self::serve_with(listener, dial)
    }

    /// Serves the listener, connecting with dial.
    fn serve_with<D, F>(listener: std::net::TcpListener, dial: D) -> io::Result<Self>
    where
        D: Fn(String, u16) -> F + Clone + Send + Sync + 'static,
        F: Future<Output = Result<TcpStream, Refused>> + Send + 'static,
    {
        listener.set_nonblocking(true)?;
        let listener = TcpListener::from_std(listener)?;
        let stop = CancellationToken::new();
        tokio::spawn(
            stop.clone()
                .run_until_cancelled_owned(accept(listener, dial, stop.clone())),
        );
        Ok(Self { stop })
    }
}

/// Serves each connection to the listener.
async fn accept<D, F>(listener: TcpListener, dial: D, stop: CancellationToken)
where
    D: Fn(String, u16) -> F + Clone + Send + Sync + 'static,
    F: Future<Output = Result<TcpStream, Refused>> + Send + 'static,
{
    loop {
        let Ok((connection, _)) = listener.accept().await else {
            // Such as for running out of descriptors, which may pass.
            tokio::time::sleep(Duration::from_millis(100)).await;
            continue;
        };
        let (dial, stopping) = (dial.clone(), stop.clone());
        let service = service_fn(move |request| {
            let (dial, stop) = (dial.clone(), stopping.clone());
            async move { Ok::<_, Infallible>(pass(request, dial, stop).await) }
        });
        tokio::spawn(
            stop.clone().run_until_cancelled_owned(
                hyper::server::conn::http1::Builder::new()
                    .preserve_header_case(true)
                    .title_case_headers(true)
                    .serve_connection(TokioIo::new(connection), service)
                    .with_upgrades(),
            ),
        );
    }
}

/// Passes a request of the command on.
async fn pass<D, F>(request: Request<Incoming>, dial: D, stop: CancellationToken) -> Response<Body>
where
    D: Fn(String, u16) -> F,
    F: Future<Output = Result<TcpStream, Refused>>,
{
    let passed = if request.method() == Method::CONNECT {
        tunnel(request, dial, stop).await
    } else {
        forward(request, dial, stop).await
    };
    passed.unwrap_or_else(Refused::answer)
}

/// Connects to the host and port that a CONNECT request names, and once the
/// command has the answer, passes the bytes of the connection both ways.
async fn tunnel<D, F>(
    request: Request<Incoming>,
    dial: D,
    stop: CancellationToken,
) -> Result<Response<Body>, Refused>
where
    D: Fn(String, u16) -> F,
    F: Future<Output = Result<TcpStream, Refused>>,
{
    let Some((host, port)) = request
        .uri()
        .authority()
        .and_then(|authority| Some((authority.host().to_owned(), authority.port_u16()?)))
    else {
        let why = "a CONNECT request names a host and a port".to_owned();
        return Err(Refused::new(StatusCode::BAD_REQUEST, why));
    };
    let mut upstream = dial(host, port).await?;
    tokio::spawn(stop.run_until_cancelled_owned(async move {
        if let Ok(upgraded) = hyper::upgrade::on(request).await {
            let _ = tokio::io::copy_bidirectional(&mut TokioIo::new(upgraded), &mut upstream).await;
        }
    }));
    Ok(Response::new(
        Empty::new().map_err(|never| match never {}).boxed(),
    ))
}

/// Sends a plain request for an absolute http URL to its host, as a request
/// for its path, and answers with the host's answer.
async fn forward<D, F>(
    mut request: Request<Incoming>,
    dial: D,
    stop: CancellationToken,
) -> Result<Response<Body>, Refused>
where
    D: Fn(String, u16) -> F,
    F: Future<Output = Result<TcpStream, Refused>>,
{
    let target = request.uri().clone();
    let (Some("http"), Some(authority)) = (target.scheme_str(), target.authority()) else {
        let why = "the proxy takes CONNECT, or a request for an absolute http URL".to_owned();
        return Err(Refused::new(StatusCode::BAD_REQUEST, why));
    };
    let (host, port) = (
        authority.host().to_owned(),
        authority.port_u16().unwrap_or(80),
    );
    let upstream = dial(host.clone(), port).await?;
    let unpassed = |error: hyper::Error| {
        let why = format!("the runner could not pass the request to {host}:{port}: {error}");
        Refused::new(StatusCode::BAD_GATEWAY, why)
    };
    let (mut sender, connection) = hyper::client::conn::http1::Builder::new()
        .preserve_header_case(true)
        .title_case_headers(true)
        .handshake(TokioIo::new(upstream))
        .await
        .map_err(unpassed)?;
    tokio::spawn(stop.run_until_cancelled_owned(connection));
    let headers = request.headers_mut();
    if !headers.contains_key(HOST)
        && let Ok(value) = HeaderValue::from_str(authority.as_str())
    {
        headers.insert(HOST, value);
    }
    headers.remove("proxy-connection");
    headers.remove(PROXY_AUTHORIZATION);
    let path = target
        .path_and_query()
        .cloned()
        .unwrap_or_else(|| PathAndQuery::from_static("/"));
    *request.uri_mut() = Uri::from(path);
    let answer = sender.send_request(request).await.map_err(unpassed)?;
    Ok(answer.map(BodyExt::boxed))
}

/// Connects to the host's port from the sandbox's network, at the first of
/// its addresses that answers, unless the host is the sandbox itself.
async fn dial(host: String, port: u16) -> Result<TcpStream, Refused> {
    // The host of an IPv6 address is in brackets.
    let name = host.trim_start_matches('[').trim_end_matches(']');
    let addresses = tokio::net::lookup_host((name, port))
        .await
        .map_err(|error| {
            let why = format!("the runner could not find {host}: {error}");
            Refused::new(StatusCode::BAD_GATEWAY, why)
        })?;
    let mut failed = None;
    let mut own = false;
    for address in addresses {
        if local(address.ip()) {
            own = true;
            continue;
        }
        match TcpStream::connect(address).await {
            Ok(connection) => return Ok(connection),
            Err(error) => failed = Some(error),
        }
    }
    Err(match failed {
        Some(error) => Refused::new(
            StatusCode::BAD_GATEWAY,
            format!("the runner could not connect to {host}:{port}: {error}"),
        ),
        None if own => Refused::new(
            StatusCode::FORBIDDEN,
            format!("{host} is the sandbox itself, which the proxy does not connect to"),
        ),
        None => Refused::new(
            StatusCode::BAD_GATEWAY,
            format!("the runner found no address of {host}"),
        ),
    })
}

/// Reports whether the address is the sandbox's own: loopback, unspecified,
/// or that of one of its interfaces, which a socket can bind.
fn local(address: IpAddr) -> bool {
    let address = address.to_canonical();
    address.is_loopback()
        || address.is_unspecified()
        || UdpSocket::bind(SocketAddr::new(address, 0)).is_ok()
}

#[cfg(test)]
mod tests {
    use std::net::Ipv6Addr;

    use tokio::io::{AsyncBufReadExt, AsyncReadExt, AsyncWriteExt, BufReader};

    use super::*;

    /// Serves a proxy whose connections all go to the server, as the
    /// command's network would, with the requests that it was asked to dial.
    async fn proxy_to(server: SocketAddr) -> (Proxy, SocketAddr) {
        let listener = std::net::TcpListener::bind((Ipv4Addr::LOCALHOST, 0)).unwrap();
        let address = listener.local_addr().unwrap();
        let proxy = Proxy::serve_with(listener, move |host: String, port| async move {
            if host == "refused.example" {
                return Err(Refused::new(StatusCode::FORBIDDEN, "not here".to_owned()));
            }
            assert_eq!((host.as_str(), port), ("api.example.com", 8443));
            TcpStream::connect(server)
                .await
                .map_err(|error| Refused::new(StatusCode::BAD_GATEWAY, error.to_string()))
        })
        .unwrap();
        (proxy, address)
    }

    /// Reads the head of an HTTP message, up to its empty line.
    async fn head(reader: &mut (impl AsyncBufReadExt + Unpin)) -> String {
        let mut head = String::new();
        loop {
            let mut line = String::new();
            reader.read_line(&mut line).await.unwrap();
            head += &line;
            if line == "\r\n" || line.is_empty() {
                return head;
            }
        }
    }

    #[tokio::test]
    async fn a_connect_request_passes_the_bytes_both_ways() {
        let server = TcpListener::bind((Ipv4Addr::LOCALHOST, 0)).await.unwrap();
        let (_proxy, address) = proxy_to(server.local_addr().unwrap()).await;
        let echo = tokio::spawn(async move {
            let (mut connection, _) = server.accept().await.unwrap();
            let mut read = [0; 4];
            connection.read_exact(&mut read).await.unwrap();
            connection.write_all(&read).await.unwrap();
        });
        let mut command = BufReader::new(TcpStream::connect(address).await.unwrap());
        command
            .write_all(
                b"CONNECT api.example.com:8443 HTTP/1.1\r\nHost: api.example.com:8443\r\n\r\n",
            )
            .await
            .unwrap();
        let answer = head(&mut command).await;
        assert!(answer.starts_with("HTTP/1.1 200"), "{answer}");
        command.write_all(b"ping").await.unwrap();
        let mut echoed = [0; 4];
        command.read_exact(&mut echoed).await.unwrap();
        assert_eq!(&echoed, b"ping");
        echo.await.unwrap();
    }

    #[tokio::test]
    async fn a_plain_request_goes_to_its_host_for_its_path() {
        let server = TcpListener::bind((Ipv4Addr::LOCALHOST, 0)).await.unwrap();
        let (_proxy, address) = proxy_to(server.local_addr().unwrap()).await;
        let answering = tokio::spawn(async move {
            let (connection, _) = server.accept().await.unwrap();
            let mut connection = BufReader::new(connection);
            let request = head(&mut connection).await;
            connection
                .write_all(
                    b"HTTP/1.1 200 OK\r\nContent-Length: 5\r\nConnection: close\r\n\r\nhello",
                )
                .await
                .unwrap();
            request
        });
        let mut command = BufReader::new(TcpStream::connect(address).await.unwrap());
        command
            .write_all(
                b"GET http://api.example.com:8443/v1/models?all=1 HTTP/1.1\r\n\
                  Host: api.example.com:8443\r\nProxy-Authorization: Basic eDp5\r\n\r\n",
            )
            .await
            .unwrap();
        let answer = head(&mut command).await;
        assert!(answer.starts_with("HTTP/1.1 200"), "{answer}");
        let mut body = [0; 5];
        command.read_exact(&mut body).await.unwrap();
        assert_eq!(&body, b"hello");
        let request = answering.await.unwrap();
        assert!(
            request.starts_with("GET /v1/models?all=1 HTTP/1.1\r\n"),
            "{request}"
        );
        assert!(
            request.contains("Host: api.example.com:8443\r\n"),
            "{request}"
        );
        assert!(
            !request.to_lowercase().contains("proxy-authorization"),
            "{request}"
        );
    }

    #[tokio::test]
    async fn a_request_that_is_not_passed_on_says_why() {
        let (_proxy, address) = proxy_to((Ipv4Addr::LOCALHOST, 1).into()).await;
        for (request, status) in [
            (
                "CONNECT refused.example:443 HTTP/1.1\r\nHost: refused.example:443\r\n\r\n",
                "403",
            ),
            (
                "GET https://api.example.com/ HTTP/1.1\r\nHost: api.example.com\r\n\r\n",
                "400",
            ),
            ("GET /local HTTP/1.1\r\nHost: localhost\r\n\r\n", "400"),
        ] {
            let mut command = BufReader::new(TcpStream::connect(address).await.unwrap());
            command.write_all(request.as_bytes()).await.unwrap();
            let answer = head(&mut command).await;
            assert!(
                answer.starts_with(&format!("HTTP/1.1 {status}")),
                "{request}: {answer}"
            );
        }
    }

    #[tokio::test]
    async fn the_proxy_does_not_connect_to_the_sandbox_itself() {
        for address in [
            IpAddr::V4(Ipv4Addr::LOCALHOST),
            IpAddr::V4(Ipv4Addr::new(127, 0, 0, 53)),
            IpAddr::V4(Ipv4Addr::UNSPECIFIED),
            IpAddr::V6(Ipv6Addr::LOCALHOST),
            IpAddr::V6(Ipv4Addr::LOCALHOST.to_ipv6_mapped()),
        ] {
            assert!(local(address), "{address}");
        }
        // An address of the documentation, which no interface has.
        assert!(!local(IpAddr::V4(Ipv4Addr::new(192, 0, 2, 1))));
        let refused = dial("localhost".to_owned(), 8080).await.unwrap_err();
        assert_eq!(refused.status, StatusCode::FORBIDDEN, "{}", refused.why);
    }
}
