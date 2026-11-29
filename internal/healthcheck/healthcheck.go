package healthcheck

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/sunliang711/mailserver/internal/config"
)

// 探针超时须小于镜像 HEALTHCHECK 的五秒超时。
const probeTimeout = 3 * time.Second

// ContainerArgs 仅在容器主进程运行同一可执行文件时复用其启动参数。
func ContainerArgs() ([]string, error) {
	return processArgs("/proc")
}

func processArgs(procDir string) ([]string, error) {
	self, err := os.Stat(filepath.Join(procDir, "self", "exe"))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("stat health check executable: %w", err)
	}
	server, err := os.Stat(filepath.Join(procDir, "1", "exe"))
	if err != nil {
		return nil, fmt.Errorf("stat server executable: %w", err)
	}
	if !os.SameFile(self, server) {
		return nil, nil
	}
	raw, err := os.ReadFile(filepath.Join(procDir, "1", "cmdline"))
	if err != nil {
		return nil, fmt.Errorf("read server arguments: %w", err)
	}
	args := strings.Split(strings.TrimSuffix(string(raw), "\x00"), "\x00")
	return args[1:], nil
}

// Run 检查本机服务，不初始化数据库、密钥或后台任务。
func Run(cfg *config.Config) error {
	scheme := "http"
	transport := &http.Transport{}
	defer transport.CloseIdleConnections()
	if cfg.TLS.Enable {
		scheme = "https"
		tlsConfig, err := localTLSConfig(cfg.TLS.Cert)
		if err != nil {
			return err
		}
		transport.TLSClientConfig = tlsConfig
	}
	client := &http.Client{
		Transport: transport,
		Timeout:   probeTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	endpoint := scheme + "://" + net.JoinHostPort("127.0.0.1", strconv.Itoa(cfg.Server.Port)) + "/healthz"
	response, err := client.Get(endpoint)
	if err != nil {
		return fmt.Errorf("request local health endpoint: %w", err)
	}
	if err := response.Body.Close(); err != nil {
		return fmt.Errorf("close health response: %w", err)
	}
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("health endpoint returned HTTP %d", response.StatusCode)
	}
	return nil
}

func localTLSConfig(certPath string) (*tls.Config, error) {
	certPEM, err := os.ReadFile(certPath)
	if err != nil {
		return nil, fmt.Errorf("read server certificate: %w", err)
	}
	block, _ := pem.Decode(certPEM)
	if block == nil || block.Type != "CERTIFICATE" {
		return nil, fmt.Errorf("server certificate contains no PEM certificate")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("parse server certificate: %w", err)
	}
	// 信任本机配置的证书，并使用证书声明的身份校验，兼容自签及域名证书。
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(certPEM) {
		return nil, fmt.Errorf("load server certificate trust")
	}
	serverName := "127.0.0.1"
	if len(cert.DNSNames) > 0 {
		serverName = strings.Replace(cert.DNSNames[0], "*.", "healthcheck.", 1)
	} else if len(cert.IPAddresses) > 0 {
		serverName = cert.IPAddresses[0].String()
	}
	return &tls.Config{
		MinVersion: tls.VersionTLS12,
		RootCAs:    roots,
		ServerName: serverName,
	}, nil
}
