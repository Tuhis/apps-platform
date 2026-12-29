FROM busybox:1.37-musl
COPY public /www
USER 1000
CMD ["httpd", "-f", "-p", "8080", "-h", "/www"]
